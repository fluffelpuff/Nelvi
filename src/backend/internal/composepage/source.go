// Package composepage turns a published Compose page into a Nexa program.
// The Core generates the source from the stored page data
// and compiles it; no client ever supplies source or a compiled program.
package composepage

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"nelvi/internal/store"
)

//go:embed page.nxsh
var declarations string

// sourceRevision changes with every change of the generated source, so that
// programs of active publications are compiled again.
const sourceRevision = "1"

// literal writes user text as a Nexa string literal. The language knows only
// these escapes; other control characters have no meaning on a page.
func literal(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if !unicode.IsControl(r) {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}

func jsonLiteral(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return literal(string(raw)), nil
}

type generator struct {
	out       strings.Builder
	templates store.ComposeTemplates
	logic     *store.ComposeLogic
	values    map[string]pageValue
	actions   map[string]string
	inputs    map[string]string
	inputKeys []string
}

type pageValue struct{ name, kind, initial string }

// Source generates the program of one page.
func Source(page store.ComposePublishedPage, templates store.ComposeTemplates) (string, error) {
	g := &generator{templates: templates, logic: page.Document.Logic, values: map[string]pageValue{}, actions: map[string]string{}, inputs: map[string]string{}}
	g.out.WriteString("@use convert\n@use strings\n\ncomponent Main() {\n")
	if err := g.declareValues(); err != nil {
		return "", err
	}
	g.out.WriteString("\tviewnml {\n\t\t<pageRoot>\n")
	if err := g.nodes(page.Document.Nodes, "", 3); err != nil {
		return "", err
	}
	g.out.WriteString("\t\t</pageRoot>\n\t}\n")
	if err := g.functions(); err != nil {
		return "", err
	}
	g.out.WriteString("}\n")
	return g.out.String(), nil
}

func scalar(raw json.RawMessage) (kind, text string, err error) {
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return "", "", err
	}
	switch v := value.(type) {
	case string:
		return "string", literal(v), nil
	case bool:
		return "bool", strconv.FormatBool(v), nil
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return "", "", err
		}
		return "int", strconv.FormatInt(n, 10), nil
	}
	return "", "", fmt.Errorf("unsupported page value")
}

func sortedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (g *generator) declareValues() error {
	if g.logic == nil {
		return nil
	}
	for i, key := range sortedKeys(g.logic.State) {
		kind, initial, err := scalar(g.logic.State[key])
		if err != nil {
			return fmt.Errorf("page value %s: %w", key, err)
		}
		value := pageValue{name: "v" + strconv.Itoa(i), kind: kind, initial: initial}
		g.values[key] = value
		fmt.Fprintf(&g.out, "\tstate %s %s = %s;\n", kind, value.name, initial)
	}
	for i, name := range sortedKeys(g.logic.Actions) {
		g.actions[name] = "a" + strconv.Itoa(i)
	}
	return nil
}

// functions writes the actions of the page and the listeners of its inputs.
// An action changes all its values or, when a number would leave the range
// the Core allows, none.
func (g *generator) functions() error {
	if g.logic == nil {
		return nil
	}
	for _, name := range sortedKeys(g.logic.Actions) {
		fmt.Fprintf(&g.out, "\tfn %s() {\n", g.actions[name])
		current, order := map[string]string{}, []string{}
		for i, step := range g.logic.Actions[name] {
			value, ok := g.values[step.Key]
			if !ok {
				return fmt.Errorf("unknown page value %s", step.Key)
			}
			old, changed := current[step.Key]
			if !changed {
				old = value.name
				order = append(order, step.Key)
			}
			next := value.initial
			switch step.Type {
			case "set":
				kind, text, err := scalar(step.Value)
				if err != nil || kind != value.kind {
					return fmt.Errorf("invalid value for %s", step.Key)
				}
				next = text
			case "toggle":
				next = "!" + old
			case "increment":
				if step.Amount == nil {
					return fmt.Errorf("invalid step for %s", step.Key)
				}
				next = old + " + " + strconv.Itoa(*step.Amount)
				if *step.Amount < 0 {
					next = old + " - " + strconv.Itoa(-*step.Amount)
				}
			case "reset":
			default:
				return fmt.Errorf("unknown step %s", step.Type)
			}
			local := "s" + strconv.Itoa(i)
			fmt.Fprintf(&g.out, "\t\t%s %s = %s;\n", value.kind, local, next)
			if step.Type == "increment" {
				fmt.Fprintf(&g.out, "\t\tif %s > 1000000 || %s < 0 - 1000000 {\n\t\t\treturn;\n\t\t}\n", local, local)
			}
			current[step.Key] = local
		}
		for _, key := range order {
			fmt.Fprintf(&g.out, "\t\t%s = %s;\n", g.values[key].name, current[key])
		}
		g.out.WriteString("\t}\n")
	}
	for _, key := range g.inputKeys {
		fmt.Fprintf(&g.out, "\tfn %s(string value) {\n\t\t%s = value;\n\t}\n", g.inputs[key], g.values[key].name)
	}
	return nil
}

func (g *generator) nodes(nodes []store.ComposeNode, prefix string, depth int) error {
	for i := range nodes {
		if err := g.node(&nodes[i], prefix+strconv.Itoa(i), depth); err != nil {
			return err
		}
	}
	return nil
}

// definition finds the published template of an element; elements without one
// use the default template of their type.
func (g *generator) definition(node *store.ComposeNode) (preset string, button *store.ComposeButtonTemplate) {
	id := node.Template
	if id == "" {
		id = map[string]string{"button": "button.primary", "heading": "heading.section", "text": "text.body", "section": "section.default"}[node.Type]
	}
	found := g.templates.Registry[id]
	return found.Preset, found.Button
}

func (g *generator) node(node *store.ComposeNode, slot string, depth int) error {
	place := ` slot="content"`
	if node.VisibleWhen != "" {
		value, ok := g.values[node.VisibleWhen]
		if !ok || value.kind != "bool" {
			return nil // The published page never showed such an element.
		}
		g.line(depth, "<if"+place+" when={"+value.name+"}>")
		place = ""
		defer g.line(depth, "</if>")
		depth++
	}
	leaf := func(tag, attributes string) { g.line(depth, "<"+tag+place+attributes+" />") }
	branch := func(tag, attributes string) error {
		if len(node.Children) == 0 {
			leaf(tag, attributes)
			return nil
		}
		g.line(depth, "<"+tag+place+attributes+">")
		if err := g.nodes(node.Children, slot+"/children/", depth+1); err != nil {
			return err
		}
		g.line(depth, "</"+tag+">")
		return nil
	}
	text := func(name, value string) string { return " " + name + "=" + braced(literal(value)) }
	flag := func(name string, value bool) string { return " " + name + "={" + strconv.FormatBool(value) + "}" }
	number := func(name string, value int) string { return " " + name + "={" + strconv.Itoa(value) + "}" }
	data := func(name string, value any) (string, error) {
		encoded, err := jsonLiteral(value)
		return " " + name + "=" + braced(encoded), err
	}
	preset, button := g.definition(node)
	switch node.Type {
	case "section":
		width := node.Width
		if width == "" && (preset == "wide" || preset == "" && node.Template == "section.wide") {
			width = "extended"
		}
		return branch("pageSection", text("width", width))
	case "layout":
		columns := 0
		if node.Template == "layout.grid" {
			columns = max(node.Columns, 2)
		}
		return branch("pageLayout", number("columns", columns)+text("gap", node.Gap)+text("collapse", node.Collapse))
	case "card":
		return branch("pageCard", "")
	case "container":
		return branch("pageContainer", text("width", node.Width)+flag("muted", node.Tone == "muted"))
	case "heading":
		hero := node.Level == 1 && (preset == "hero" || preset == "" && node.Template != "heading.section")
		leaf("pageHeading", number("level", node.Level)+flag("hero", hero)+text("value", node.Text))
	case "text":
		value := literal(node.Text)
		if state, ok := g.values[node.StateKey]; ok {
			shown := map[string]string{"string": state.name, "bool": "convert::BoolToString(" + state.name + ")", "int": "convert::IntToString(" + state.name + ")"}[state.kind]
			value = "strings::Join(string[]{" + value + ", " + shown + `}, "")`
		}
		leaf("pageText", " value="+braced(value)+flag("muted", preset == "muted" || preset == "" && node.Template == "text.muted"))
	case "button":
		secondary := preset == "secondary" || preset == "" && node.Template == "button.secondary"
		look := ""
		if button == nil && !secondary {
			button = g.templates.ButtonPrimary
			if button == nil {
				standard := store.DefaultComposeButtonPrimary()
				button = &standard
			}
		}
		if button != nil {
			raw, err := json.Marshal(button)
			if err != nil {
				return err
			}
			look = string(raw)
		}
		attributes := text("label", node.Label) + text("href", node.Href) + flag("active", node.Action != "") + flag("secondary", secondary) + text("look", look)
		if action, ok := g.actions[node.Action]; ok {
			attributes += " on:press={" + action + "}"
		}
		leaf("pageButton", attributes)
	case "link":
		leaf("pageLink", text("label", node.Label)+text("href", node.Href))
	case "image":
		leaf("pageImage", text("src", node.Src)+text("alt", node.Alt)+text("caption", node.Caption)+text("fit", node.Fit)+text("aspect", node.Aspect))
	case "divider":
		leaf("pageDivider", "")
	case "navigation":
		leaf("pageNavigation", "")
	case "form":
		attributes := text("label", node.Label)
		if action, ok := g.actions[node.Action]; ok {
			attributes += " on:submit={" + action + "}"
		}
		return branch("pageForm", attributes)
	case "input":
		value, ok := g.values[node.StateKey]
		if !ok || value.kind != "string" {
			return fmt.Errorf("input without a text value")
		}
		if g.inputs[node.StateKey] == "" {
			g.inputs[node.StateKey] = "i" + strconv.Itoa(len(g.inputKeys))
			g.inputKeys = append(g.inputKeys, node.StateKey)
		}
		leaf("pageInput", text("label", node.Label)+text("kind", node.InputKind)+text("placeholder", node.Placeholder)+flag("required", node.Required)+" value={"+value.name+"} on:change={"+g.inputs[node.StateKey]+"}")
	case "submission-form":
		config, err := data("config", node.SubmissionForm)
		if err != nil {
			return err
		}
		leaf("pageSubmissionForm", config+text("position", slot))
	case "interactive":
		config, err := data("config", node.Interaction)
		if err != nil {
			return err
		}
		leaf("pageInteractive", config+text("position", slot))
	case "public-collection":
		items, err := data("items", node.PublicItems)
		if err != nil {
			return err
		}
		leaf("pageCollection", text("title", node.PublicTitle)+flag("cards", node.PublicLayout != "list")+items)
	case "app":
		// The program names only the place of the app; the Core resolves which
		// app belongs to it and who may use it.
		form, err := data("entityForm", node.EntityForm)
		if err != nil {
			return err
		}
		collection, err := data("entityCollection", node.EntityCollection)
		if err != nil {
			return err
		}
		leaf("pageApp", text("position", slot)+text("display", node.Display)+text("visitorEntry", node.VisitorEntry)+form+collection)
	default:
		return fmt.Errorf("unknown element %s", node.Type)
	}
	return nil
}

func braced(expression string) string { return "{" + expression + "}" }

func (g *generator) line(depth int, text string) {
	g.out.WriteString(strings.Repeat("\t", depth))
	g.out.WriteString(text)
	g.out.WriteByte('\n')
}
