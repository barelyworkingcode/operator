package page

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"testing"
)

func TestAppContract(t *testing.T) {
	raw, err := os.ReadFile("../../docs/app-api.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Methods          []string `json:"methods"`
		TerminalControls []string `json:"terminal_controls"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(relayed)); !slices.Equal(doc.Methods, got) {
		t.Errorf("methods mismatch:\n doc: %v\n go:  %v", doc.Methods, got)
	}
	if got := slices.Sorted(maps.Keys(terminalControls)); !slices.Equal(doc.TerminalControls, got) {
		t.Errorf("terminal_controls mismatch:\n doc: %v\n go:  %v", doc.TerminalControls, got)
	}
}
