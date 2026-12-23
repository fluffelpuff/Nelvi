package store

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ComposeNode is one element of a page. A page is a tree of typed nodes; none of
// the fields accepts author CSS, HTML, scripts or arbitrary attributes.
type ComposeNode struct {
	Type     string `json:"type"`
	Template string `json:"template,omitempty"`
	Columns  int    `json:"columns,omitempty"`
	Gap      string `json:"gap,omitempty"`
	// Named renderer presets; no author CSS or arbitrary breakpoints.
	Collapse string        `json:"collapse,omitempty"`
	Width    string        `json:"width,omitempty"`
	Text     string        `json:"text,omitempty"`
	Label    string        `json:"label,omitempty"`
	Href     string        `json:"href,omitempty"`
	Level    int           `json:"level,omitempty"`
	Children []ComposeNode `json:"children,omitempty"`
	Action   string        `json:"action,omitempty"`
	StateKey string        `json:"stateKey,omitempty"`
	// Input of a local form. It writes a page value and is never sent anywhere.
	InputKind   string `json:"inputKind,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Required    bool   `json:"required,omitempty"`
	VisibleWhen string `json:"visibleWhen,omitempty"`
	// Renderer-owned image/card presentation presets. No CSS, arbitrary HTML or JS.
	Src     string `json:"src,omitempty"`
	Alt     string `json:"alt,omitempty"`
	Fit     string `json:"fit,omitempty"`
	Aspect  string `json:"aspect,omitempty"`
	Caption string `json:"caption,omitempty"`
	Tone    string `json:"tone,omitempty"`
	// Core-form and curated collection retain their V1 data authority. Public
	// projection strips private collection selectors before browser delivery.
	SubmissionForm   *ComposeSubmissionForm   `json:"submissionForm,omitempty"`
	PublicCollection *ComposePublicCollection `json:"publicCollection,omitempty"`
	PublicItems      []ComposePublicItem      `json:"publicItems,omitempty"`
	PublicTitle      string                   `json:"publicTitle,omitempty"`
	PublicLayout     string                   `json:"publicLayout,omitempty"`
	Interaction      *ComposeInteraction      `json:"interaction,omitempty"`
	// Fragment references are draft-only; Core expands them before publication.
	Fragment  string            `json:"fragment,omitempty"`
	Overrides map[string]string `json:"overrides,omitempty"`
	// The app reference is a publication-only locator. Core authorization is
	// ALWAYS resolved from the signed published site/path/slot, never from JSON.
	AppID                      string                   `json:"appId,omitempty"`
	Display                    string                   `json:"display,omitempty"`
	GuestAllowed               bool                     `json:"guestAllowed,omitempty"`
	VisitorEntry               string                   `json:"visitorEntry,omitempty"`
	VisitorRegistrationAllowed *bool                    `json:"visitorRegistrationAllowed,omitempty"`
	EntityForm                 *ComposeEntityForm       `json:"entityForm,omitempty"`
	EntityCollection           *ComposeEntityCollection `json:"entityCollection,omitempty"`
}

// ComposeDocument is the only page format. Pages and publications saved in an
// earlier format are converted when they are read (compose_legacy.go).
type ComposeDocument struct {
	Version int           `json:"version"`
	Nodes   []ComposeNode `json:"nodes"`
	Logic   *ComposeLogic `json:"logic,omitempty"`
}

const (
	composeDocumentVersion = 3
	maxComposeRootNodes    = 96
	// Columns of an earlier page become one section each, so a converted page can
	// hold more nodes and levels than the 96 blocks and 4 levels it was built from.
	maxComposeNodes = 384
	maxComposeDepth = 8
)

func cloneComposeDocument(source *ComposeDocument) *ComposeDocument {
	if source == nil {
		return nil
	}
	cloned := &ComposeDocument{Version: source.Version, Logic: cloneComposeLogic(source.Logic)}
	var copyNodes func([]ComposeNode) []ComposeNode
	copyNodes = func(nodes []ComposeNode) []ComposeNode {
		if nodes == nil {
			return nil
		}
		result := make([]ComposeNode, len(nodes))
		for i, node := range nodes {
			result[i] = node
			result[i].Children = copyNodes(node.Children)
			if node.EntityForm != nil {
				f := *node.EntityForm
				f.Fields = append([]ComposeEntityFormField(nil), f.Fields...)
				result[i].EntityForm = &f
			}
			if node.EntityCollection != nil {
				c := *node.EntityCollection
				if c.DetailAction != nil {
					a := *c.DetailAction
					c.DetailAction = &a
				}
				result[i].EntityCollection = &c
			}
			if node.SubmissionForm != nil {
				form := *node.SubmissionForm
				form.Fields = append([]ComposeEntityFormField(nil), form.Fields...)
				result[i].SubmissionForm = &form
			}
			if node.PublicCollection != nil {
				collection := *node.PublicCollection
				collection.RecordIDs = append([]string(nil), collection.RecordIDs...)
				result[i].PublicCollection = &collection
			}
			result[i].PublicItems = append([]ComposePublicItem(nil), node.PublicItems...)
			if node.Interaction != nil {
				interaction := *node.Interaction
				interaction.Items = append([]ComposeInteractionItem(nil), interaction.Items...)
				result[i].Interaction = &interaction
			}
			if node.Overrides != nil {
				result[i].Overrides = make(map[string]string, len(node.Overrides))
				for k, v := range node.Overrides {
					result[i].Overrides[k] = v
				}
			}
			if node.VisitorRegistrationAllowed != nil {
				allowed := *node.VisitorRegistrationAllowed
				result[i].VisitorRegistrationAllowed = &allowed
			}
		}
		return result
	}
	cloned.Nodes = copyNodes(source.Nodes)
	return cloned
}

func validComposeText(value string, max int) bool {
	return len(value) > 0 && len(value) <= max && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}

// Headings and paragraphs may contain line breaks.
func validComposeBody(value string) bool {
	return validComposeText(strings.ReplaceAll(value, "\n", " "), 4096)
}

func validComposeDocument(doc *ComposeDocument) bool {
	if doc == nil || doc.Version != composeDocumentVersion || doc.Nodes == nil || len(doc.Nodes) > maxComposeRootNodes || !validComposeLogic(doc.Logic) {
		return false
	}
	count := 0
	var walk func([]ComposeNode, int, bool) bool
	walk = func(nodes []ComposeNode, depth int, inForm bool) bool {
		if depth > maxComposeDepth {
			return false
		}
		for _, n := range nodes {
			count++
			if count > maxComposeNodes || n.Type == "" {
				return false
			}
			// Only references may carry per-instance data; they are resolved and
			// revalidated by the Core before a snapshot becomes public.
			if n.Type != "fragment" && (n.Fragment != "" || len(n.Overrides) != 0) {
				return false
			}
			if n.Type != "input" && (n.InputKind != "" || n.Placeholder != "" || n.Required) {
				return false
			}
			if n.Type != "image" && (n.Src != "" || n.Alt != "" || n.Fit != "" || n.Aspect != "" || n.Caption != "") {
				return false
			}
			if n.Type != "container" && n.Tone != "" ||
				n.Type != "layout" && n.Collapse != "" ||
				n.Type != "section" && n.Type != "container" && n.Width != "" ||
				n.Type != "submission-form" && n.SubmissionForm != nil ||
				n.Type != "public-collection" && (n.PublicCollection != nil || len(n.PublicItems) != 0 || n.PublicTitle != "" || n.PublicLayout != "") ||
				n.Type != "interactive" && n.Interaction != nil {
				return false
			}
			// App admission metadata is allowed ONLY on app nodes. Other
			// components must never smuggle execution permissions through JSON.
			if n.Type != "app" && (n.AppID != "" || n.Display != "" || n.GuestAllowed || n.VisitorEntry != "" || n.VisitorRegistrationAllowed != nil || n.EntityForm != nil || n.EntityCollection != nil) {
				return false
			}
			// Cross-check every binding against a declared page value.
			if n.VisibleWhen != "" && (doc.Logic == nil || !validComposeLogicName(n.VisibleWhen) || composeValueKind(doc.Logic, n.VisibleWhen) != "boolean") {
				return false
			}
			if n.StateKey != "" && (n.Type != "text" && n.Type != "input" || doc.Logic == nil || !validComposeLogicName(n.StateKey) || composeValueKind(doc.Logic, n.StateKey) == "" || n.Type == "input" && composeValueKind(doc.Logic, n.StateKey) != "string") {
				return false
			}
			if n.Action != "" && (n.Type != "button" && n.Type != "form" || doc.Logic == nil || !validComposeLogicName(n.Action) || len(doc.Logic.Actions[n.Action]) == 0) {
				return false
			}
			// A type has exactly the fields belonging to it; reject even innocent
			// looking mismatches to stop author-supplied hidden behaviors.
			switch n.Type {
			case "submission-form":
				if n.Template != "submission-form.core" || !ValidComposeSubmissionForm(n.SubmissionForm) ||
					n.Children != nil || n.Action != "" || n.StateKey != "" || n.VisibleWhen != "" ||
					n.Text != "" || n.Label != "" || n.Href != "" || n.Level != 0 || n.Columns != 0 || n.Gap != "" {
					return false
				}
			case "public-collection":
				if n.Template != "public-collection.curated" || !validComposePublicCollection(n.PublicCollection) ||
					n.Children != nil || n.Action != "" || n.StateKey != "" || n.VisibleWhen != "" ||
					n.Text != "" || n.Label != "" || n.Href != "" || n.Level != 0 || n.Columns != 0 || n.Gap != "" {
					return false
				}
				// PublicItems are generated by Core only; never accepted in drafts.
				if len(n.PublicItems) != 0 || n.PublicTitle != "" || n.PublicLayout != "" {
					return false
				}
			case "interactive":
				if n.Template != "interactive.default" || !validComposeInteraction(n.Interaction) || n.Children != nil ||
					n.Action != "" || n.StateKey != "" || n.VisibleWhen != "" || n.Text != "" || n.Label != "" ||
					n.Href != "" || n.Level != 0 || n.Columns != 0 || n.Gap != "" {
					return false
				}
			case "link":
				if n.Template != "link.default" || !validComposeText(n.Label, 120) || !validComposePublicLink(n.Href) ||
					n.Children != nil || n.Action != "" || n.StateKey != "" || n.Text != "" || n.Level != 0 || n.Columns != 0 || n.Gap != "" {
					return false
				}
			case "form":
				if inForm || n.Template != "form.local" || !validComposeText(n.Label, 120) ||
					n.Action == "" || n.Href != "" || n.StateKey != "" || n.Columns != 0 || n.Gap != "" ||
					n.Level != 0 || n.Text != "" || n.Children == nil || len(n.Children) < 1 || len(n.Children) > 8 || !walk(n.Children, depth+1, true) {
					return false
				}
			case "input":
				if !inForm || n.Template != "input.default" || !validComposeText(n.Label, 120) ||
					!validComposeLogicName(n.StateKey) || composeValueKind(doc.Logic, n.StateKey) != "string" ||
					(n.InputKind != "text" && n.InputKind != "email" && n.InputKind != "textarea") ||
					len(n.Placeholder) > 120 || strings.IndexFunc(n.Placeholder, unicode.IsControl) >= 0 ||
					n.Action != "" || n.Href != "" || n.Text != "" || n.Children != nil || n.Columns != 0 || n.Gap != "" || n.Level != 0 {
					return false
				}
			case "fragment":
				if !validComposeFragmentName(n.Fragment) || n.Template != "" || n.Children != nil || n.Columns != 0 || n.Gap != "" || n.Text != "" || n.Label != "" || n.Href != "" || n.Level != 0 || n.Action != "" || n.StateKey != "" || n.VisibleWhen != "" || len(n.Overrides) > 12 {
					return false
				}
				for k, v := range n.Overrides {
					if !validComposeFragmentOverride(k, v) {
						return false
					}
				}
			case "app":
				// App IDs are only retained in private draft/publication data;
				// public projections redact them before browser delivery.
				// No app-supplied HTML, scripts, URLs, CSS, descriptors or grants.
				if (n.Template != "app.inline" || n.Display != "inline") && (n.Template != "app.page" || n.Display != "page" || depth != 0 || len(doc.Nodes) != 1) || !validComposeAppID(n.AppID) ||
					!validComposeEntityForm(n.EntityForm) || !validComposeEntityCollection(n.EntityCollection) ||
					(n.VisitorEntry != "" && n.VisitorEntry != "login" && n.VisitorEntry != "register") ||
					n.Children != nil || n.Columns != 0 || n.Gap != "" || n.Text != "" || n.Label != "" ||
					n.Href != "" || n.Level != 0 || n.Action != "" || n.StateKey != "" {
					return false
				}
			case "image":
				if n.Template != "image.default" || !validComposePublicImageURL(n.Src) ||
					!validComposeText(n.Alt, 240) || (n.Fit != "cover" && n.Fit != "contain") ||
					(n.Aspect != "wide" && n.Aspect != "square" && n.Aspect != "portrait" && n.Aspect != "natural") ||
					len(n.Caption) > 240 || !utf8.ValidString(n.Caption) || strings.IndexFunc(n.Caption, unicode.IsControl) >= 0 ||
					n.Children != nil || n.Text != "" || n.Label != "" || n.Href != "" ||
					n.Action != "" || n.StateKey != "" || n.Columns != 0 || n.Gap != "" || n.Level != 0 {
					return false
				}
			case "card", "container":
				if n.Type == "container" && n.Width != "" && n.Width != "narrow" && n.Width != "standard" && n.Width != "wide" {
					return false
				}
				if n.Type == "container" && n.Tone != "" && n.Tone != "default" && n.Tone != "muted" {
					return false
				}
				if n.Template != n.Type+".default" || len(n.Children) > maxComposeRootNodes ||
					n.Text != "" || n.Label != "" || n.Href != "" || n.Src != "" || n.Alt != "" ||
					n.Fit != "" || n.Aspect != "" || n.Columns != 0 || n.Gap != "" ||
					n.Level != 0 || n.Action != "" || n.StateKey != "" || !walk(n.Children, depth+1, inForm) {
					return false
				}
			case "divider":
				if n.Template != "divider.default" || n.Children != nil || n.Columns != 0 || n.Gap != "" ||
					n.Text != "" || n.Label != "" || n.Href != "" || n.Level != 0 ||
					n.Action != "" || n.StateKey != "" {
					return false
				}
			case "layout":
				// Responsive layout presets. Columns and spacing are bounded
				// choices; the browser chooses styles from trusted CSS classes.
				if n.Template != "layout.stack" && n.Template != "layout.grid" {
					return false
				}
				if n.Children == nil || len(n.Children) < 1 || len(n.Children) > 4 ||
					n.Text != "" || n.Label != "" || n.Href != "" || n.Level != 0 ||
					(n.Gap != "" && n.Gap != "small" && n.Gap != "normal" && n.Gap != "large") {
					return false
				}
				if n.Template == "layout.grid" {
					if n.Collapse != "" && n.Collapse != "tablet" && n.Collapse != "mobile" {
						return false
					}
					if (n.Columns != 2 && n.Columns != 3) || len(n.Children) != n.Columns {
						return false
					}
				} else if n.Columns != 0 || n.Collapse != "" {
					return false
				}
				if !walk(n.Children, depth+1, inForm) {
					return false
				}
			case "section":
				if n.Width != "" && n.Width != "narrow" && n.Width != "standard" && n.Width != "wide" {
					return false
				}
				if n.Template != "" && !validComposeTemplateName("section", n.Template) {
					return false
				}
				if len(n.Children) > maxComposeRootNodes || n.Text != "" || n.Label != "" || n.Href != "" || n.Level != 0 || n.Columns != 0 || n.Gap != "" || !walk(n.Children, depth+1, inForm) {
					return false
				}
			case "heading":
				if n.Template != "" && !validComposeTemplateName("heading", n.Template) {
					return false
				}
				if n.Columns != 0 || n.Gap != "" || n.Children != nil || !validComposeBody(n.Text) || n.Label != "" || n.Href != "" || n.Level < 1 || n.Level > 3 {
					return false
				}
			case "text":
				if n.Template != "" && !validComposeTemplateName("text", n.Template) {
					return false
				}
				if n.Columns != 0 || n.Gap != "" || n.Children != nil || (n.StateKey == "" && !validComposeBody(n.Text)) || (n.StateKey != "" && n.Text != "" && !validComposeBody(n.Text)) || n.Label != "" || n.Href != "" || n.Level != 0 {
					return false
				}
			case "button":
				if n.Template != "" && !validComposeTemplateName("button", n.Template) {
					return false
				}
				if n.Columns != 0 || n.Gap != "" || n.Children != nil || n.Text != "" || !validComposeText(n.Label, 120) || (n.Action == "" && !validComposePublicLink(n.Href) || n.Action != "" && n.Href != "") || n.Level != 0 {
					return false
				}
			case "navigation":
				// Navigation links are supplied by the Core publication, not by
				// arbitrary author URLs or Core queries.
				if n.Template != "" && n.Template != "navigation.default" {
					return false
				}
				if n.Columns != 0 || n.Gap != "" || n.Children != nil || n.Text != "" || n.Label != "" || n.Href != "" || n.Level != 0 {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
	return walk(doc.Nodes, 0, false)
}

// Referenced state exists and has a validated primitive type.
func composeValueKind(p *ComposeLogic, key string) string {
	if p == nil {
		return ""
	}
	raw, ok := p.State[key]
	if !ok {
		return ""
	}
	kind, valid := composeLogicScalar(raw)
	if !valid {
		return ""
	}
	return kind
}

// Called during publication with exactly the resolved, immutable scoped registry.
// Draft validation allows well-formed references, but publishing rejects missing
// or deleted variants so a page cannot silently change appearance.
func composeTemplatesDefined(doc *ComposeDocument, templates ComposeTemplates) bool {
	if doc == nil {
		return true
	}
	var walk func([]ComposeNode) bool
	walk = func(nodes []ComposeNode) bool {
		for _, n := range nodes {
			switch n.Type {
			case "button", "heading", "text", "section":
				if n.Template != "" {
					if value, ok := templates.Registry[n.Template]; !ok || value.Kind != n.Type {
						return false
					}
				}
			}
			if !walk(n.Children) {
				return false
			}
		}
		return true
	}
	return walk(doc.Nodes)
}

// ComposeNodeAtSlot follows a slot such as "2/children/0" through a published
// page. Slots are positions in the tree; they carry no permission.
func ComposeNodeAtSlot(nodes []ComposeNode, slot string) *ComposeNode {
	if len(slot) == 0 || len(slot) > 128 {
		return nil
	}
	parts := strings.Split(slot, "/")
	for pos := 0; pos < len(parts); pos += 2 {
		index, err := strconv.Atoi(parts[pos])
		if err != nil || strconv.Itoa(index) != parts[pos] || index < 0 || index >= len(nodes) {
			return nil
		}
		node := &nodes[index]
		if pos+1 == len(parts) {
			return node
		}
		if parts[pos+1] != "children" {
			return nil
		}
		switch node.Type {
		case "section", "layout", "card", "container":
			nodes = node.Children
		default:
			return nil
		}
	}
	return nil
}

// ComposeAppNode reports the display mode of an app slot of a published page.
func ComposeAppNode(nodes []ComposeNode, slot string) (string, bool) {
	node := ComposeNodeAtSlot(nodes, slot)
	if node == nil || node.Type != "app" {
		return "", false
	}
	return node.Display, node.Display == "inline" || node.Display == "page"
}

// ComposeFormNode returns the Core form published at a slot.
func ComposeFormNode(nodes []ComposeNode, slot string) *ComposeSubmissionForm {
	if node := ComposeNodeAtSlot(nodes, slot); node != nil && node.Type == "submission-form" {
		return node.SubmissionForm
	}
	return nil
}

// parseComposeDocument reads a saved page for publication: unknown fields and
// everything the validator does not know are refused.
func parseComposeDocument(raw json.RawMessage) (ComposeDocument, error) {
	if len(raw) == 0 || len(raw) > maxComposeDocumentBytes {
		return ComposeDocument{}, ErrComposeInvalid
	}
	type plain ComposeDocument
	var doc plain
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return ComposeDocument{}, ErrComposeInvalid
	}
	var trailing any
	if decoder.Decode(&trailing) != io.EOF {
		return ComposeDocument{}, ErrComposeInvalid
	}
	result := ComposeDocument(doc)
	if !validComposeDocument(&result) {
		return ComposeDocument{}, ErrComposeInvalid
	}
	return result, nil
}
