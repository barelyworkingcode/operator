package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	MaxAssetRows     = 500
	DefaultAssetRows = 100

	maxAssetLine  = 4 << 20 // a journal line the node parses for one asset
	maxLabelRunes = 100
)

var assetIDForm = regexp.MustCompile(`^a([0-9]{1,12})-([0-9]{1,2})$`)

// AssetRef is on a transcript entry. It holds no path.
type AssetRef struct {
	ID     string `json:"id"`              // "a<byte offset of the journal line>-<k>"
	Name   string `json:"name"`            // the display name: block "image-<n>"; file the cleaned base name
	Origin string `json:"origin"`          // block | write | markdown
	Bytes  int    `json:"bytes,omitempty"` // block only, from the base64 length
}

type AssetParams struct {
	Name     string `json:"name"`
	ID       string `json:"id"`
	Download bool   `json:"download,omitempty"` // ask for the bytes of a file that is not inline
}

type AssetResult struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	File   string `json:"file"`             // the name a download is saved under
	State  string `json:"state"`            // ok | missing | too_large | refused
	Reason string `json:"reason,omitempty"` // refused: outside | hidden | special | invalid | changed | type
	Why    string `json:"why,omitempty"`    // a fixed sentence for the state or reason; no path
	Type   string `json:"type,omitempty"`   // from the bytes
	Bytes  int64  `json:"bytes,omitempty"`
	Inline bool   `json:"inline"`
	Data   []byte `json:"data,omitempty"` // state ok only: always when inline, else only when Download
}

type AssetsParams struct {
	Name  string `json:"name"`
	Limit int    `json:"limit,omitempty"`
}

// AssetRow is an AssetResult without Data and Why.
type AssetRow struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	File   string `json:"file"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	Type   string `json:"type,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
	Inline bool   `json:"inline"`
	Entry  int    `json:"entry"` // the transcript entry number it came from
	Origin string `json:"origin"`
}

type AssetsResult struct {
	Name   string     `json:"name"`
	Assets []AssetRow `json:"assets"` // the newest Limit, oldest first
	Total  int        `json:"total"`
}

// assetLabel is the display name of the k-th asset of a line: image-<n> for a block, else the base
// name with every rune outside letters, digits, marks and "._ -()+," replaced by "_". It is never a path.
func assetLabel(a adapter.Asset, k int) string {
	if a.Origin == "block" {
		return "image-" + strconv.Itoa(a.Block)
	}
	name := a.Path
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	runes := 0
	for _, r := range name {
		if runes == maxLabelRunes {
			break
		}
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), unicode.IsMark(r), strings.ContainsRune("._ -()+,", r):
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		runes++
	}
	label := b.String()
	if strings.Trim(label, ". ") == "" {
		return "asset-" + strconv.Itoa(k)
	}
	return label
}

// assetRefs numbers the assets of a line's entries from 1 in entry order. The ids and the transcript,
// the listing and the single read all count this way.
func assetRefs(off int64, k *int, as []adapter.Asset) []AssetRef {
	if len(as) == 0 {
		return nil
	}
	refs := make([]AssetRef, len(as))
	for i, a := range as {
		*k++
		refs[i] = AssetRef{ID: fmt.Sprintf("a%d-%d", off, *k), Name: assetLabel(a, *k), Origin: a.Origin, Bytes: a.Bytes}
	}
	return refs
}

// lineAssets is the assets of one journal line, in the order of the ids.
func lineAssets(a adapter.Adapter, line []byte) []adapter.Asset {
	t, ok := a.(adapter.Transcriber)
	if !ok {
		return nil
	}
	var out []adapter.Asset
	for _, e := range t.Entries(line) {
		out = append(out, e.Assets...)
	}
	return out
}

// assetsAtOffset replays out.jsonl through a fresh transcriber up to off for stateful adapters
// whose entry at off assembled earlier delta lines.
func assetsAtOffset(rec *Record, a adapter.Adapter, off int64) ([]adapter.Asset, error) {
	if _, ok := a.(adapter.Transcriber); !ok {
		return nil, nil
	}
	fresh, err := adapterOf(rec)
	if err != nil {
		return nil, err
	}
	t, ok := fresh.(adapter.Transcriber)
	if !ok {
		return nil, nil
	}
	lines, err := readLinesAt(filepath.Join(rec.Dir(), outFile))
	if err != nil {
		return nil, err
	}
	for _, ol := range lines {
		if ol.off > off {
			break
		}
		if _, ok := markerOf(ol.text); ok {
			continue
		}
		entries := t.Entries(ol.text)
		if ol.off == off {
			var out []adapter.Asset
			for _, e := range entries {
				out = append(out, e.Assets...)
			}
			return out, nil
		}
	}
	return nil, nil
}

// assetMarks are the "[asset: name]" lines of one record. They come from the record's structured
// assets, never from text, so a reply that holds such a line is still text.
func assetMarks(rec adapter.Record) []string {
	var out []string
	for i, a := range rec.Assets {
		out = append(out, "[asset: "+assetLabel(a, i+1)+"]")
	}
	return out
}

// offLine is a journal line and the byte offset it starts at.
type offLine struct {
	off  int64
	text []byte
}

// eachLine calls fn with each whole line of the journal from offset from, and the offset it starts at. The line
// is valid only during fn. A last line with no newline is not passed; end is the offset after the last whole line.
func eachLine(path string, from int64, fn func(off int64, line []byte) error) (end int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return from, err
	}
	defer f.Close()
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return from, err
	}
	br := bufio.NewReaderSize(f, 64<<10)
	var buf []byte
	end = from
	for {
		buf = buf[:0]
		for {
			chunk, rerr := br.ReadSlice('\n')
			buf = append(buf, chunk...)
			if rerr == nil {
				break
			}
			if !errors.Is(rerr, bufio.ErrBufferFull) {
				if errors.Is(rerr, io.EOF) {
					return end, nil
				}
				return end, rerr
			}
		}
		if err := fn(end, buf[:len(buf)-1]); err != nil {
			return end, err
		}
		end += int64(len(buf))
	}
}

// readLinesAt is readLines from the start of the journal, keeping each line's offset.
func readLinesAt(path string) ([]offLine, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []offLine
	var off int64
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return lines, nil
			}
			return lines, err
		}
		lines = append(lines, offLine{off: off, text: line[:len(line)-1]})
		off += int64(len(line))
	}
}

var errLineGone = errors.New("no such line")
var errLineLong = errors.New("line too long")

// readLineAt is the one whole line that starts at off. The byte before off must end a line.
func readLineAt(path string, off int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if off > 0 {
		var prev [1]byte
		if n, err := f.ReadAt(prev[:], off-1); n != 1 || prev[0] != '\n' {
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			return nil, errLineGone
		}
	}
	br := bufio.NewReader(io.LimitReader(io.NewSectionReader(f, off, 1<<62), maxAssetLine+2))
	line, err := br.ReadBytes('\n')
	switch {
	case err == nil && len(line)-1 > maxAssetLine:
		return nil, errLineLong
	case err == nil:
		return line[:len(line)-1], nil
	case errors.Is(err, io.EOF) && len(line) > maxAssetLine:
		return nil, errLineLong
	case errors.Is(err, io.EOF):
		return nil, errLineGone
	}
	return nil, err
}

func (m *Manager) asset(_ context.Context, req serve.Request) (any, error) {
	var p AssetParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`asset params are {"name", "id", "download"}; id is like a1842-2`)
	}
	idm := assetIDForm.FindStringSubmatch(p.ID)
	if idm == nil {
		return nil, badParams(`asset params are {"name", "id", "download"}; id is like a1842-2`)
	}
	off, _ := strconv.ParseInt(idm[1], 10, 64)
	k, _ := strconv.Atoi(idm[2])
	if k < 1 {
		return nil, badParams(`asset params are {"name", "id", "download"}; id is like a1842-2`)
	}
	rec, _, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	notFound := &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("session %s has no asset %s", p.Name, p.ID), Hint: "run: op assets " + p.Name}
	if isTerminalSession(rec) {
		return nil, notFound
	}
	a, err := adapterOf(rec)
	if err != nil {
		return nil, err
	}
	line, err := readLineAt(filepath.Join(rec.Dir(), outFile), off)
	switch {
	case errors.Is(err, errLineGone):
		return nil, notFound
	case errors.Is(err, errLineLong):
		return AssetResult{ID: p.ID, State: assetTooLarge, Why: "the entry is over 4 MiB"}, nil
	case err != nil:
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "cannot read the output of session " + p.Name, Hint: "run: op ps " + p.Name}
	}
	assets := lineAssets(a, line)
	if k > len(assets) {
		assets, err = assetsAtOffset(rec, a, off)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "cannot read the output of session " + p.Name, Hint: "run: op ps " + p.Name}
		}
		if k > len(assets) {
			return nil, notFound
		}
	}
	folder := m.assetFolder(rec)
	defer folder.close()
	res := resolveAsset(a, folder, assets[k-1], k, line, p.ID, p.Download)
	m.logAsset(rec.Name(), res, req.Trace)
	return res, nil
}

func (m *Manager) assetFolder(rec *Record) *assetFolder {
	return openAssetFolder(rec.Meta().Dir, filepath.Dir(m.root))
}

func (m *Manager) logAsset(session string, res AssetResult, trace string) {
	switch res.State {
	case assetOK:
		m.log(session, "session.asset", "debug", fmt.Sprintf("asset %s of %s read", res.ID, session), trace, nil)
	case assetRefused:
		m.log(session, "session.asset", "warn", fmt.Sprintf("asset %s of %s refused (%s)", res.ID, session, res.Reason), trace, nil)
	}
}

// resolveAsset reads one asset of a journal line. A block comes from the line, a file from the folder.
func resolveAsset(ad adapter.Adapter, folder *assetFolder, a adapter.Asset, k int, line []byte, id string, download bool) AssetResult {
	label := assetLabel(a, k)
	res := AssetResult{ID: id, Name: label, File: label}
	var out fileOutcome
	if a.Origin == "block" {
		out = resolveBlock(ad, a, line)
		if out.typ != "" {
			res.File = label + "." + extOfMime(out.typ)
		}
	} else {
		out = folder.resolve(a.Path, download)
	}
	res.State, res.Reason, res.Type, res.Bytes, res.Inline, res.Data = out.state, out.reason, out.typ, out.size, out.inline, out.data
	res.Why = assetWhy(out.state, out.reason, out.size)
	return res
}

func extOfMime(mime string) string {
	for _, k := range []imageKind{kindPNG, kindJPEG, kindGIF, kindWebP} {
		if k.mime == mime {
			return k.ext
		}
	}
	return "bin"
}

// resolveBlock checks the image block of a line: a known type, whole, within the caps.
func resolveBlock(ad adapter.Adapter, a adapter.Asset, line []byte) fileOutcome {
	if a.Bytes > MaxAssetBytes {
		return fileOutcome{state: assetTooLarge, size: int64(a.Bytes)}
	}
	br, ok := ad.(adapter.BlockReader)
	if !ok {
		return refusal(reasonType)
	}
	data, ok := br.BlockData(line, a.Block)
	if !ok || !completeImage(data) {
		if len(data) > MaxAssetBytes {
			return fileOutcome{state: assetTooLarge, size: int64(len(data))}
		}
		return refusal(reasonType)
	}
	k, _ := sniffKind(data)
	return fileOutcome{state: assetOK, typ: k.mime, size: int64(len(data)), inline: true, data: data}
}

func (m *Manager) assets(_ context.Context, req serve.Request) (any, error) {
	var p AssetsParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`assets params are {"name", "limit"}`)
	}
	if p.Limit == 0 {
		p.Limit = DefaultAssetRows
	}
	if p.Limit < 1 || p.Limit > MaxAssetRows {
		return nil, badParams("limit is 1 to %d", MaxAssetRows)
	}
	rec, _, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	res := AssetsResult{Name: p.Name, Assets: []AssetRow{}}
	if isTerminalSession(rec) {
		return res, nil
	}
	a, err := adapterOf(rec)
	if err != nil {
		return nil, err
	}
	lines, err := readLinesAt(filepath.Join(rec.Dir(), outFile))
	if err != nil {
		return nil, readFailed(rec, err)
	}
	type item struct {
		entry int
		ref   AssetRef
		asset adapter.Asset
		k     int
		line  []byte
	}
	var items []item
	for i, e := range entriesOf(a, lines, m.nodeName(), rec.Dir()) {
		for j, ref := range e.Assets {
			k, _ := strconv.Atoi(ref.ID[strings.LastIndexByte(ref.ID, '-')+1:])
			items = append(items, item{entry: i + 1, ref: ref, asset: e.Entry.Assets[j], k: k, line: e.line})
		}
	}
	res.Total = len(items)
	items = items[max(0, len(items)-p.Limit):]
	folder := m.assetFolder(rec)
	defer folder.close()
	for _, it := range items {
		r := resolveAsset(a, folder, it.asset, it.k, it.line, it.ref.ID, false)
		res.Assets = append(res.Assets, AssetRow{ID: r.ID, Name: r.Name, File: r.File, State: r.State, Reason: r.Reason,
			Type: r.Type, Bytes: r.Bytes, Inline: r.Inline, Entry: it.entry, Origin: it.ref.Origin})
	}
	return res, nil
}
