package dsagent

import (
	"encoding/json"
	"testing"
)

// TestT_RF_50_CatalogVisualization: eunomia:visualization on a dataset and a distribution reaches the domain.
func TestT_RF_50_CatalogVisualization(t *testing.T) {
	raw := `{"@id":"urn:catalog:1","dataset":[{"@id":"urn:dataset:v","dct:title":"Weather",
	  "eunomia:visualization":{"@type":"@json","@value":{"chart":"line","x":"date","y":["temp"],"unit":"°C"}},
	  "distribution":[{"@id":"urn:distribution:v","format":"http+pull",
	    "https://w3id.org/eunomia/v1/visualization":"{\"chart\":\"bar\",\"x\":\"station\",\"y\":\"rain\"}"}]}]}`
	cat := parseCatalog(json.RawMessage(raw))
	ds := cat.Datasets[0]
	if ds.Visualization == nil || ds.Visualization.Chart != "line" || ds.Visualization.Unit != "°C" {
		t.Fatalf("dataset hint: %+v", ds.Visualization)
	}
	d := ds.Distributions[0].Visualization
	if d == nil || d.Chart != "bar" || d.X != "station" || len(d.Y) != 1 || d.Y[0] != "rain" || d.Source != "provider" {
		t.Fatalf("distribution hint: %+v", d)
	}
}
