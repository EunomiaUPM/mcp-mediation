package dsagent

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

// node is a compacted JSON-LD object decoded loosely: keys may come with or without a prefix.
type node map[string]json.RawMessage

func (n node) raw(keys ...string) json.RawMessage {
	for _, k := range keys {
		for _, cand := range []string{k, "dcat:" + k, "dct:" + k, "dcterms:" + k, "odrl:" + k, "foaf:" + k} {
			if v, ok := n[cand]; ok && len(v) > 0 && string(v) != "null" {
				return v
			}
		}
	}
	return nil
}

// str reads a plain or language-tagged string (string, {"en": ...}, {"@value": ...} or an array of those).
func (n node) str(keys ...string) string {
	return text(n.raw(keys...))
}

func text(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		// Prefer English, then the first value.
		var first string
		for _, a := range arr {
			var obj map[string]any
			if json.Unmarshal(a, &obj) == nil {
				if lang, _ := obj["@language"].(string); strings.HasPrefix(lang, "en") {
					if v, ok := obj["@value"].(string); ok {
						return v
					}
				}
			}
			if t := text(a); t != "" && first == "" {
				first = t
			}
		}
		return first
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil {
		if v, ok := obj["@value"]; ok {
			return text(v)
		}
		if v, ok := obj["@id"]; ok {
			return text(v)
		}
		for _, lang := range []string{"en", "es"} {
			if v, ok := obj[lang]; ok {
				return text(v)
			}
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if t := text(obj[k]); t != "" {
				return t
			}
		}
	}
	return ""
}

// strs reads a string-or-array value.
func (n node) strs(keys ...string) []string {
	raw := n.raw(keys...)
	if len(raw) == 0 {
		return nil
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		var out []string
		for _, a := range arr {
			if t := text(a); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	if t := text(raw); t != "" {
		return []string{t}
	}
	return nil
}

// nodes reads an object-or-array value as a list of nodes; bare strings become {"@id": s}.
func (n node) nodes(keys ...string) []node {
	return toNodes(n.raw(keys...))
}

func toNodes(raw json.RawMessage) []node {
	if len(raw) == 0 {
		return nil
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) != nil {
		arr = []json.RawMessage{raw}
	}
	var out []node
	for _, a := range arr {
		var obj node
		if json.Unmarshal(a, &obj) == nil {
			out = append(out, obj)
			continue
		}
		var s string
		if json.Unmarshal(a, &s) == nil && s != "" {
			id, _ := json.Marshal(s)
			out = append(out, node{"@id": id})
		}
	}
	return out
}

func (n node) id() string {
	if s := n.str("@id"); s != "" {
		return s
	}
	return n.str("id", "identifier")
}

// graph returns the @graph members of a listing, or the object itself.
func graph(body []byte) []node {
	var top node
	if json.Unmarshal(body, &top) != nil {
		var arr []node
		_ = json.Unmarshal(body, &arr)
		return arr
	}
	if g := top["@graph"]; len(g) > 0 {
		return toNodes(g)
	}
	if items := top["items"]; len(items) > 0 {
		return toNodes(items)
	}
	return []node{top}
}

// visualization reads the provider's rendering hint (eunomia:visualization), compacted or expanded.
func (n node) visualization() *core.Visualization {
	for _, k := range []string{"visualization", "eunomia:visualization", core.VisualizationIRI} {
		if v, ok := n[k]; ok {
			return core.VisualizationFrom(v, "provider")
		}
	}
	return nil
}
