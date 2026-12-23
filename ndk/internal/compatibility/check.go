// Package compatibility checks offline which Core functions a compiled Nexa
// application uses and whether its manifest declares their permissions.
// It does not grant permissions or substitute for runtime authorization.
package compatibility

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"

	"nelvi/internal/nar"
)

const ProductVersion = "1.0.0"

//go:embed contracts/functions.json
var functionContract []byte

type function struct {
	Method      string   `json:"method"`
	AppCallable bool     `json:"appCallable"`
	Dynamic     bool     `json:"dynamic"`
	Permissions []string `json:"permissions"`
}

// Issue is a stable CLI/JSON diagnostic with an actionable description.
type Issue struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	File    string `json:"file,omitempty"`
	Message string `json:"message"`
}
type Report struct {
	Target   string  `json:"target"`
	AppID    string  `json:"appId"`
	Errors   int     `json:"errors"`
	Warnings int     `json:"warnings"`
	Issues   []Issue `json:"issues"`
}

func (r *Report) add(level, code, file, message string) {
	r.Issues = append(r.Issues, Issue{Level: level, Code: code, File: file, Message: message})
	if level == "error" {
		r.Errors++
	} else {
		r.Warnings++
	}
}

// uses reports whether a compiled program imports nelvi::name. An import is
// stored as the two constants "nelvi" and name, each a tag byte, its length
// and its text.
func uses(program []byte, name string) bool {
	entry := []byte("\x0b\x05nelvi\x0b")
	entry = binary.AppendUvarint(entry, uint64(len(name)))
	return bytes.Contains(program, append(entry, name...))
}

// Check inspects a NAR app. The Nexa compiler has already rejected unknown
// functions, tags and wrong types.
func Check(doc *nar.Document, target string) (Report, error) {
	if target != ProductVersion {
		return Report{}, fmt.Errorf("unsupported target Nelvi %q; supported target: %s", target, ProductVersion)
	}
	if doc.Format != nar.FormatApp {
		return Report{}, fmt.Errorf("compatibility check requires a .napp / app project")
	}
	if err := doc.Validate(); err != nil {
		return Report{}, err
	}
	var functions map[string]function
	if err := json.Unmarshal(functionContract, &functions); err != nil {
		return Report{}, err
	}
	names := make([]string, 0, len(functions))
	for name := range functions {
		names = append(names, name)
	}
	slices.Sort(names)
	r := Report{Target: target, AppID: doc.ID, Issues: []Issue{}}
	if permission := doc.App.LaunchPermission; permission != "" && !slices.Contains(doc.Permissions, permission) {
		r.add("error", "launch-permission-undeclared", "app.json", fmt.Sprintf("launchPermission %q is absent from permissions", permission))
	}
	for _, res := range doc.Resources {
		if res.Type != nar.ResourceTypeNexa {
			continue
		}
		for _, name := range names {
			if !uses(res.Content, name) {
				continue
			}
			info := functions[name]
			if !info.AppCallable {
				r.add("error", "method-not-app-callable", res.ID, fmt.Sprintf("nelvi::%s (Core method %q) is not callable from apps", name, info.Method))
				continue
			}
			for _, permission := range info.Permissions {
				if !slices.Contains(doc.Permissions, permission) {
					r.add("error", "missing-permission", res.ID, fmt.Sprintf("nelvi::%s requires %q in app permissions", name, permission))
				}
			}
			if info.Dynamic {
				r.add("warning", "dynamic-authorization", res.ID, fmt.Sprintf("nelvi::%s requires additional server-side, resource-specific authorization", name))
			}
		}
	}
	return r, nil
}
