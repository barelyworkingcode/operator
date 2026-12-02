package main

import (
	"os"
	"strings"
)

// modelArg is the value of --model, or -m for the codex terminal; empty when none was given.
var modelArg string

// modelName is the model the stand-in reports; STANDIN_NO_MODEL set makes it report none.
func modelName() string {
	if os.Getenv("STANDIN_NO_MODEL") != "" {
		return ""
	}
	if modelArg != "" {
		return modelArg
	}
	return "standin-model"
}

// unknownModelText is what the real claude answers on the first turn of a model it does not know.
func unknownModelText(name string) string {
	return "There's an issue with the selected model (" + name + "). It may not exist or you may not have access to it."
}

// unknownModel is true when --model named a model the stand-in refuses: one starting "unknown-".
func unknownModel() bool { return strings.HasPrefix(modelArg, "unknown-") }
