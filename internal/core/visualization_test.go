package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestT_RF_50_VisualizationHintForms: a provider hint is read as object, JSON string, JSON-LD literal or array,
// with prefixed keys; unknown charts and oversized text are dropped or capped.
func TestT_RF_50_VisualizationHintForms(t *testing.T) {
	cases := map[string]string{
		"object":  `{"chart":"line","x":"date","y":["temp","rain"],"unit":"°C"}`,
		"string":  `"{\"chart\":\"line\",\"x\":\"date\",\"y\":[\"temp\",\"rain\"],\"unit\":\"°C\"}"`,
		"@value":  `{"@type":"@json","@value":{"chart":"line","x":"date","y":["temp","rain"],"unit":"°C"}}`,
		"array":   `[{"@value":"{\"chart\":\"line\",\"x\":\"date\",\"y\":[\"temp\",\"rain\"],\"unit\":\"°C\"}"}]`,
		"prefix":  `{"eunomia:chart":"line","eunomia:x":"date","eunomia:y":["temp","rain"],"eunomia:unit":"°C"}`,
		"iri":     `{"https://w3id.org/eunomia/v1/chart":"line","https://w3id.org/eunomia/v1/x":"date","https://w3id.org/eunomia/v1/y":["temp","rain"],"https://w3id.org/eunomia/v1/unit":"°C"}`,
		"y-alone": `{"chart":"LINE","x":"date","y":["temp","rain"],"unit":"°C"}`,
	}
	for name, raw := range cases {
		v := VisualizationFrom(json.RawMessage(raw), "provider")
		if v == nil || v.Chart != "line" || v.X != "date" || len(v.Y) != 2 || v.Unit != "°C" || v.Source != "provider" {
			t.Errorf("%s: %+v", name, v)
		}
	}
	if v := VisualizationFrom(json.RawMessage(`{"chart":"pie3d","x":"a"}`), "provider"); v == nil || v.Chart != "" || v.X != "a" {
		t.Errorf("unknown chart must be dropped, keeping the rest: %+v", v)
	}
	for _, raw := range []string{``, `null`, `"not json"`, `42`, `{}`, `{"chart":"nope"}`, `[]`} {
		if v := VisualizationFrom(json.RawMessage(raw), "provider"); v != nil {
			t.Errorf("%q must give no hint, got %+v", raw, v)
		}
	}
	long := strings.Repeat("x", 500)
	v := VisualizationFrom(json.RawMessage(`{"title":"`+long+`\u0007","y":["a","b","c","d","e","f","g","h","i","j","k","l"]}`), "provider")
	if v == nil || len(v.Title) != 200 || strings.ContainsRune(v.Title, 7) || len(v.Y) != 10 {
		t.Fatalf("caps not applied: title=%d y=%d", len(v.Title), len(v.Y))
	}
}

// TestT_RF_50_VisualizationPriority: config wins over the distribution read, which wins over the dataset.
func TestT_RF_50_VisualizationPriority(t *testing.T) {
	ds := Dataset{ID: "urn:dataset:1", Visualization: &Visualization{Chart: "bar", Source: "provider"},
		Distributions: []Distribution{
			{ID: "urn:distribution:a", Pull: true, Visualization: &Visualization{Chart: "line", Source: "provider"}},
			{ID: "urn:distribution:b", Pull: true},
		}}
	clock := newClock()
	v := NewVisualizations(map[string]Visualization{"urn:dataset:9": {Chart: "scatter", X: "a", Y: []string{"b"}}}, clock.Now)
	if got := v.Resolve(ds, "urn:distribution:a"); got == nil || got.Chart != "line" {
		t.Fatalf("distribution hint first: %+v", got)
	}
	if got := v.Resolve(ds, "urn:distribution:b"); got == nil || got.Chart != "bar" {
		t.Fatalf("dataset hint when the distribution has none: %+v", got)
	}
	if got := v.Resolve(ds, ""); got == nil || got.Chart != "bar" {
		t.Fatalf("dataset hint for the dataset as a whole: %+v", got)
	}
	ds.ID = "urn:dataset:9"
	if got := v.Resolve(ds, "urn:distribution:a"); got == nil || got.Chart != "scatter" || got.Source != "config" {
		t.Fatalf("config must win: %+v", got)
	}
	if got, ok := v.Cached("urn:dataset:1"); !ok || got == nil || got.Chart != "bar" {
		t.Fatalf("provider hint must be cached: %+v %v", got, ok)
	}
	clock.After(11 * 60e9)
	if _, ok := v.Cached("urn:dataset:1"); ok {
		t.Fatal("cache must expire")
	}
	var none *Visualizations
	if none.Resolve(ds, "") != nil || none.Local("x") != nil {
		t.Fatal("a nil resolver gives no hints")
	}
}

// TestT_RF_50_QueryCarriesVisualization: query_data_service returns the provider hint, also on a reused transfer
// after the cache expired and when reading by transfer_id only.
func TestT_RF_50_QueryCarriesVisualization(t *testing.T) {
	f := newFixture()
	for i := range f.conn.catalog.Datasets {
		if f.conn.catalog.Datasets[i].ID == "urn:dataset:1" {
			f.conn.catalog.Datasets[i].Visualization = &Visualization{Chart: "bar", X: "a", Y: []string{"a"}, Source: "provider"}
		}
	}
	f.acc.cfg.Viz = NewVisualizations(nil, f.clock.Now)
	out, err := f.acc.QueryDataService(ctx, QueryInput{DatasetID: "urn:dataset:1"})
	if err != nil || out.Visualization == nil || out.Visualization.Chart != "bar" {
		t.Fatalf("first read: %+v %v", out.Visualization, err)
	}
	f.acc.cfg.Viz = NewVisualizations(nil, f.clock.Now) // a restart forgets the cache
	out, err = f.acc.QueryDataService(ctx, QueryInput{TransferID: out.TransferID})
	if err != nil || out.Visualization == nil || out.Visualization.Chart != "bar" {
		t.Fatalf("transfer_id read: %+v %v", out.Visualization, err)
	}
	f.acc.cfg.Viz = nil
	if out, _ = f.acc.QueryDataService(ctx, QueryInput{TransferID: out.TransferID}); out.Visualization != nil {
		t.Fatal("no resolver, no hint")
	}
}
