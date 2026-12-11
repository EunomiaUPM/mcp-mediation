package core

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode"
)

// VisualizationIRI is the catalog property a provider uses to say how a dataset or distribution is best shown.
const VisualizationIRI = "https://w3id.org/eunomia/v1/visualization"

// Visualization is a rendering hint for a dataset's data. Clients (the MCP Apps data view, or the LLM itself)
// use it before inferring a chart from the columns.
type Visualization struct {
	Chart   string            `json:"chart,omitempty" jsonschema:"table, bar, line or scatter"`
	X       string            `json:"x,omitempty" jsonschema:"column for the x axis or categories"`
	Y       []string          `json:"y,omitempty" jsonschema:"numeric columns to plot"`
	Title   string            `json:"title,omitempty"`
	Unit    string            `json:"unit,omitempty" jsonschema:"unit of the y values"`
	Columns []string          `json:"columns,omitempty" jsonschema:"columns to show, in order"`
	Labels  map[string]string `json:"labels,omitempty" jsonschema:"display names by column"`
	Rows    string            `json:"rows,omitempty" jsonschema:"key holding the rows when the data is an object"`
	Source  string            `json:"source,omitempty" jsonschema:"provider (its catalog) or config (this server)"`
}

var charts = map[string]bool{"table": true, "bar": true, "line": true, "scatter": true}

// VisualizationFrom reads a hint from catalog JSON: an object, a JSON string, a JSON-LD @value or @json literal, or
// an array holding one of them. Anything unusable yields nil; provider text is trimmed and length-capped.
func VisualizationFrom(raw json.RawMessage, source string) *Visualization {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return nil
	}
	for range 4 {
		switch x := v.(type) {
		case []any:
			if len(x) == 0 {
				return nil
			}
			v = x[0]
			continue
		case string:
			var inner any
			if json.Unmarshal([]byte(x), &inner) != nil {
				return nil
			}
			v = inner
			continue
		case map[string]any:
			if inner, ok := x["@value"]; ok {
				v = inner
				continue
			}
			return visualizationFromMap(x, source)
		}
		return nil
	}
	return nil
}

func visualizationFromMap(m map[string]any, source string) *Visualization {
	get := func(k string) any {
		for _, c := range []string{k, "eunomia:" + k, "https://w3id.org/eunomia/v1/" + k} {
			if v, ok := m[c]; ok {
				return v
			}
		}
		return nil
	}
	strs := func(v any) []string {
		var out []string
		switch x := v.(type) {
		case string:
			out = append(out, x)
		case []any:
			for _, e := range x {
				if s, ok := e.(string); ok {
					out = append(out, s)
				}
			}
		}
		return out
	}
	str := func(v any) string {
		if s := strs(v); len(s) > 0 {
			return s[0]
		}
		return ""
	}
	viz := Visualization{Chart: strings.ToLower(str(get("chart"))), X: str(get("x")), Y: strs(get("y")),
		Title: str(get("title")), Unit: str(get("unit")), Columns: strs(get("columns")), Rows: str(get("rows")),
		Source: source}
	if lm, ok := get("labels").(map[string]any); ok {
		viz.Labels = map[string]string{}
		for k, v := range lm {
			if s, ok := v.(string); ok {
				viz.Labels[k] = s
			}
		}
	}
	return viz.Normalize()
}

// Normalize drops unknown charts and caps every field; it returns nil when nothing useful is left.
func (v Visualization) Normalize() *Visualization {
	if !charts[v.Chart] {
		v.Chart = ""
	}
	v.X, v.Title, v.Unit, v.Rows = clean(v.X, 128), clean(v.Title, 200), clean(v.Unit, 32), clean(v.Rows, 64)
	v.Y, v.Columns = cleanList(v.Y, 10), cleanList(v.Columns, 100)
	if len(v.Labels) > 0 {
		labels := map[string]string{}
		for k, l := range v.Labels {
			if k, l = clean(k, 128), clean(l, 128); k != "" && l != "" && len(labels) < 100 {
				labels[k] = l
			}
		}
		v.Labels = labels
	}
	if len(v.Labels) == 0 {
		v.Labels = nil
	}
	if v.Chart == "" && v.X == "" && len(v.Y) == 0 && len(v.Columns) == 0 && v.Labels == nil && v.Rows == "" && v.Title == "" {
		return nil
	}
	return &v
}

func clean(s string, n int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
	if len(s) > n {
		s = s[:n]
	}
	return s
}

func cleanList(in []string, n int) []string {
	var out []string
	for _, s := range in {
		if s = clean(s, 128); s != "" && len(out) < n {
			out = append(out, s)
		}
	}
	return out
}

// Visualizations resolves the hint for a dataset: this server's config first, then the provider's distribution,
// then its dataset. Provider hints are cached so reused transfers do not fetch the catalog again.
type Visualizations struct {
	local map[string]Visualization
	ttl   time.Duration
	now   func() time.Time

	mu    sync.Mutex
	cache map[string]cachedViz
}

type cachedViz struct {
	viz *Visualization
	at  time.Time
}

func NewVisualizations(local map[string]Visualization, now func() time.Time) *Visualizations {
	if now == nil {
		now = time.Now
	}
	return &Visualizations{local: local, ttl: 10 * time.Minute, now: now, cache: map[string]cachedViz{}}
}

// Local returns the config hint for a dataset, if any.
func (v *Visualizations) Local(datasetID string) *Visualization {
	if v == nil {
		return nil
	}
	if l, ok := v.local[datasetID]; ok {
		if n := l.Normalize(); n != nil {
			n.Source = "config"
			return n
		}
	}
	return nil
}

// Resolve picks the hint for a dataset read through distID (empty: the dataset's own hint, else its first pull
// distribution's) and remembers the provider's choice.
func (v *Visualizations) Resolve(ds Dataset, distID string) *Visualization {
	if v == nil {
		return nil
	}
	if l := v.Local(ds.ID); l != nil {
		return l
	}
	var found *Visualization
	for _, d := range ds.Distributions {
		if d.Visualization != nil && ((distID != "" && d.ID == distID) || (distID == "" && d.Pull && found == nil)) {
			found = d.Visualization
		}
	}
	if found == nil || (distID == "" && ds.Visualization != nil) {
		found = ds.Visualization
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.cache) > 512 {
		clear(v.cache)
	}
	v.cache[ds.ID] = cachedViz{viz: found, at: v.now()}
	return found
}

// Cached returns the last provider hint seen for a dataset; ok is false when it must be fetched again.
func (v *Visualizations) Cached(datasetID string) (*Visualization, bool) {
	if v == nil {
		return nil, true
	}
	if l := v.Local(datasetID); l != nil {
		return l, true
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	c, ok := v.cache[datasetID]
	if !ok || v.now().Sub(c.at) > v.ttl {
		return nil, false
	}
	return c.viz, true
}
