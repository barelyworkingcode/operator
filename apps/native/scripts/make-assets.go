//go:build ignore

// Generates apps/native/App/Assets.xcassets (app icons for iOS and macOS,
// and the iOS launch screen mark and background color) from geometry only,
// with no external fonts or dependencies.
//
// Run from apps/native:
//
//	go run scripts/make-assets.go
package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

type rgb struct{ r, g, b float64 }

func hex(v uint32) rgb {
	return rgb{float64(v>>16&0xff) / 255.0, float64(v>>8&0xff) / 255.0, float64(v&0xff) / 255.0}
}

var (
	bgTopLeft     = hex(0x2d3846)
	bgBottomRight = hex(0x101720)
	wellCol       = hex(0x0c121a)
	rimLight      = hex(0x4a5868)
	ringHigh      = hex(0xeef3f8)
	ringMid       = hex(0xb4c0cd)
	glassCenter   = hex(0x0d1520)
	glassEdge     = hex(0x080d14)
	glassReflect  = hex(0x3a7fa8)
	chevronCore   = hex(0x5cc8ff)
	chevronHigh   = hex(0x8fe0ff)
)

// Radii as fractions of the full icon width.
const (
	wellR      = 0.415
	ringOuterR = 0.365
	ringInnerR = 0.270
)

func lerp(a, b, t float64) float64 {
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return a + (b-a)*t
}

func lerpRGB(a, b rgb, t float64) rgb {
	return rgb{lerp(a.r, b.r, t), lerp(a.g, b.g, t), lerp(a.b, b.b, t)}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func toByte(v float64) uint8 {
	return uint8(math.Round(clamp01(v) * 255.0))
}

// smoothstep returns 0 for x <= e0, 1 for x >= e1.
func smoothstep(e0, e1, x float64) float64 {
	t := clamp01((x - e0) / (e1 - e0))
	return t * t * (3 - 2*t)
}

// sdRoundedBox returns the signed distance to an axis-aligned rounded box
// centered at the origin with half-extents (bx, by) and corner radius r.
func sdRoundedBox(px, py, bx, by, r float64) float64 {
	qx := math.Abs(px) - bx + r
	qy := math.Abs(py) - by + r
	out := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	in := math.Min(math.Max(qx, qy), 0)
	return out + in - r
}

// sdSegment returns the distance from (px, py) to the segment (ax, ay)-(bx, by).
func sdSegment(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	h := clamp01(((px-ax)*dx + (py-ay)*dy) / (dx*dx + dy*dy))
	return math.Hypot(px-ax-dx*h, py-ay-dy*h)
}

func addRGB(c, d rgb, k float64) rgb {
	return rgb{clamp01(c.r + d.r*k), clamp01(c.g + d.g*k), clamp01(c.b + d.b*k)}
}

// sampleMark evaluates the Monolith Aperture mark (recessed well, silver
// ring, dark glass, cyan chevron) over a plate whose half-size is scale,
// centered at (0, 0).
func sampleMark(nx, ny, scale float64) rgb {
	// Width-fraction coordinates: the plate spans [-0.5, 0.5].
	x := nx / scale * 0.5
	y := ny / scale * 0.5
	r := math.Hypot(x, y)
	// Light comes from the top-left: lit is +1 on surfaces facing it.
	lit := 0.0
	if r > 1e-9 {
		lit = -(x + y) / (r * math.Sqrt2)
	}

	c := lerpRGB(bgTopLeft, bgBottomRight, (x+y+1)*0.5)

	switch {
	case r > wellR:
		// Soft contact shadow just outside the well.
		c = addRGB(c, rgb{-1, -1, -1}, 0.06*math.Exp(-(r-wellR)/0.012))

	case r > ringOuterR:
		c = wellCol
		// Chamfer rim at the well's outer edge.
		k := smoothstep(wellR-0.016, wellR, r)
		c = lerpRGB(c, rimLight, k*(0.35+0.45*lit))
		// Shadow cast by the raised ring onto the well.
		c = addRGB(c, rgb{-1, -1, -1}, 0.04*math.Exp(-(r-ringOuterR)/0.01))

	case r >= ringInnerR:
		// Brushed satin: bright toward the top-left and bottom-right.
		h := clamp01(math.Abs(x+y) / (ringOuterR * math.Sqrt2))
		c = lerpRGB(ringMid, ringHigh, smoothstep(0.3, 1.0, h))
		a := math.Atan2(y, x)
		streak := 0.012 * math.Sin(a*140+1.5*math.Sin(a*17))
		c = addRGB(c, rgb{1, 1, 1}, streak)
		// Bevels: the outer edge catches light top-left, the inner edge bottom-right.
		u := (r - ringInnerR) / (ringOuterR - ringInnerR)
		outer := smoothstep(0.82, 1.0, u)
		inner := 1 - smoothstep(0.0, 0.18, u)
		c = addRGB(c, rgb{1, 1, 1}, 0.28*(outer-inner)*lit)

	default:
		c = lerpRGB(glassCenter, glassEdge, smoothstep(0, ringInnerR, r))
		// Ambient reflection: a faint arc on the upper-left glass.
		ref := math.Exp(-math.Pow((r-0.205)/0.03, 2)) * clamp01(lit)
		c = addRGB(c, glassReflect, 0.22*ref)
		// Inner shadow under the ring lip.
		c = addRGB(c, rgb{-1, -1, -1}, 0.05*math.Exp(-(ringInnerR-r)/0.01))

		// Right-pointing rounded-cap chevron, shifted right so its mass sits centred.
		const w = 0.034
		ax, tx, ty := 0.058, -0.040, 0.098
		dist := math.Min(sdSegment(x, y, tx, -ty, ax, 0), sdSegment(x, y, tx, ty, ax, 0)) - w
		if dist <= 0 {
			c = lerpRGB(chevronCore, chevronHigh, smoothstep(0.35, 1.0, -dist/w))
		} else {
			glow := 0.55*math.Exp(-dist/0.022) + 0.12*math.Exp(-r*r/0.012)
			c = addRGB(c, chevronCore, glow)
		}
	}
	return c
}

// renderOpaqueIcon renders a full-bleed opaque square icon (for iOS).
func renderOpaqueIcon(size int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	const samples = 4
	invS := 1.0 / float64(size)
	invN := 1.0 / float64(samples*samples)

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var rr, gg, bb float64
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					u := (float64(x) + (float64(sx)+0.5)/samples) * invS
					v := (float64(y) + (float64(sy)+0.5)/samples) * invS
					nx := u*2.0 - 1.0
					ny := v*2.0 - 1.0
					c := sampleMark(nx, ny, 1.0)
					rr += c.r
					gg += c.g
					bb += c.b
				}
			}
			img.SetRGBA(x, y, color.RGBA{
				R: toByte(rr * invN),
				G: toByte(gg * invN),
				B: toByte(bb * invN),
				A: 255,
			})
		}
	}
	return img
}

// renderPlateIcon renders a macOS-style rounded-square badge with transparent
// margin and subtle drop shadow (used for macOS AppIcon and iOS LaunchMark).
func renderPlateIcon(size int, plateFraction float64, withShadow bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const samples = 4
	invS := 1.0 / float64(size)
	invN := 1.0 / float64(samples*samples)

	half := plateFraction  // half-extent in [-1, 1] coordinates
	corner := half * 0.447 // ~22.35% of full plate width

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var pr, pg, pb, pa float64 // premultiplied accumulation
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					u := (float64(x) + (float64(sx)+0.5)/samples) * invS
					v := (float64(y) + (float64(sy)+0.5)/samples) * invS
					nx := u*2.0 - 1.0
					ny := v*2.0 - 1.0

					d := sdRoundedBox(nx, ny, half, half, corner)
					var sr, sg, sb, sa float64

					if withShadow {
						ds := sdRoundedBox(nx, ny-0.025, half, half, corner)
						if ds > -0.02 && ds < 0.14 {
							sh := (1.0 - smoothstep(-0.02, 0.14, ds)) * 0.24
							sa = sh
						}
					}

					if d <= 0 {
						c := sampleMark(nx, ny, half)
						// Subtle top rim highlight inside the plate.
						if d > -0.016 && ny < 0 {
							rim := (1.0 - (-d / 0.016)) * 0.14 * clamp01(-ny/half)
							c.r = clamp01(c.r + rim)
							c.g = clamp01(c.g + rim)
							c.b = clamp01(c.b + rim)
						}
						sr, sg, sb, sa = c.r, c.g, c.b, 1.0
					}

					pr += sr * sa
					pg += sg * sa
					pb += sb * sa
					pa += sa
				}
			}
			a := pa * invN
			if a <= 1e-6 {
				img.SetNRGBA(x, y, color.NRGBA{})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{
					R: toByte((pr * invN) / a),
					G: toByte((pg * invN) / a),
					B: toByte((pb * invN) / a),
					A: toByte(a),
				})
			}
		}
	}
	return img
}

func writePNG(path string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(path, b, 0o644)
}

func main() {
	root := filepath.Join("App", "Assets.xcassets")
	if err := os.MkdirAll(root, 0o755); err != nil {
		fatal(err)
	}

	catalogInfo := map[string]any{
		"author":  "xcode",
		"version": 1,
	}

	must(writeJSON(filepath.Join(root, "Contents.json"), map[string]any{
		"info": catalogInfo,
	}))

	// 1. AppIcon.appiconset (iOS 1024 universal + macOS 16..512 @1x/@2x).
	appIconDir := filepath.Join(root, "AppIcon.appiconset")
	must(writePNG(filepath.Join(appIconDir, "icon-ios-1024.png"), renderOpaqueIcon(1024)))

	type macSpec struct {
		size  string
		scale string
		px    int
		file  string
	}
	macSpecs := []macSpec{
		{"16x16", "1x", 16, "icon-mac-16.png"},
		{"16x16", "2x", 32, "icon-mac-32.png"},
		{"32x32", "1x", 32, "icon-mac-32.png"},
		{"32x32", "2x", 64, "icon-mac-64.png"},
		{"128x128", "1x", 128, "icon-mac-128.png"},
		{"128x128", "2x", 256, "icon-mac-256.png"},
		{"256x256", "1x", 256, "icon-mac-256.png"},
		{"256x256", "2x", 512, "icon-mac-512.png"},
		{"512x512", "1x", 512, "icon-mac-512.png"},
		{"512x512", "2x", 1024, "icon-mac-1024.png"},
	}

	written := map[string]bool{}
	images := []map[string]any{
		{
			"filename": "icon-ios-1024.png",
			"idiom":    "universal",
			"platform": "ios",
			"size":     "1024x1024",
		},
	}
	for _, s := range macSpecs {
		if !written[s.file] {
			must(writePNG(filepath.Join(appIconDir, s.file), renderPlateIcon(s.px, 0.805, true)))
			written[s.file] = true
		}
		images = append(images, map[string]any{
			"filename": s.file,
			"idiom":    "mac",
			"scale":    s.scale,
			"size":     s.size,
		})
	}
	must(writeJSON(filepath.Join(appIconDir, "Contents.json"), map[string]any{
		"images": images,
		"info":   catalogInfo,
	}))

	// 2. LaunchBackground.colorset (light and dark).
	bgDir := filepath.Join(root, "LaunchBackground.colorset")
	must(writeJSON(filepath.Join(bgDir, "Contents.json"), map[string]any{
		"colors": []map[string]any{
			{
				"idiom": "universal",
				"color": map[string]any{
					"color-space": "srgb",
					"components": map[string]string{
						"alpha": "1.000",
						"blue":  "0xF8",
						"green": "0xF7",
						"red":   "0xF4",
					},
				},
			},
			{
				"appearances": []map[string]string{
					{"appearance": "luminosity", "value": "dark"},
				},
				"idiom": "universal",
				"color": map[string]any{
					"color-space": "srgb",
					"components": map[string]string{
						"alpha": "1.000",
						"blue":  "0x20",
						"green": "0x17",
						"red":   "0x10",
					},
				},
			},
		},
		"info": catalogInfo,
	}))

	// 3. LaunchMark.imageset (@1x 120, @2x 240, @3x 360).
	markDir := filepath.Join(root, "LaunchMark.imageset")
	markSpecs := []struct {
		scale string
		px    int
		file  string
	}{
		{"1x", 120, "launch-mark@1x.png"},
		{"2x", 240, "launch-mark@2x.png"},
		{"3x", 360, "launch-mark@3x.png"},
	}
	markImages := make([]map[string]any, 0, len(markSpecs))
	for _, s := range markSpecs {
		must(writePNG(filepath.Join(markDir, s.file), renderPlateIcon(s.px, 0.84, true)))
		markImages = append(markImages, map[string]any{
			"filename": s.file,
			"idiom":    "universal",
			"scale":    s.scale,
		})
	}
	must(writeJSON(filepath.Join(markDir, "Contents.json"), map[string]any{
		"images": markImages,
		"info":   catalogInfo,
	}))

	fmt.Println("wrote", root)
}

func must(err error) {
	if err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
