package manifest

import (
	"strings"
	"testing"
)

func TestGroupedManifest(t *testing.T) {
	const doc = `apiVersion: craggy.io/bundle/v2
metadata: {id: fixture, version: 1.2.0}
contracts:
  - {id: policy, format: example.policy@1, path: config/policy.yaml}
resources:
  - {id: worker, format: example.worker@1, path: work.yaml, assets: [assets/file.bin]}
attachments:
  - {id: test, format: example.test@1, path: tests/test.yaml}
`
	m, diags := Parse([]byte(doc))
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	entries := m.Entries()
	if len(entries) != 3 || entries[1].Section != "resources" || entries[1].Kind != "example.worker@1" {
		t.Fatal(entries)
	}
	entries[0].Path = "config/replacement.yaml"
	m.SetEntries(entries)
	data, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	again, diags := Parse(data)
	if len(diags) != 0 || len(again.Entries()) != 3 || again.Contracts[0].Path != entries[0].Path || again.Attachments[0].ID != "test" || len(again.Resources[0].Assets) != 1 {
		t.Fatal(string(data), diags)
	}
	for _, bad := range []string{strings.Replace(doc, "/v2", "/v1", 1), doc + "contributions: []\n", strings.Replace(doc, "id: test", "id: policy", 1), strings.Replace(doc, "format:", "kind:", 1), strings.Replace(doc, "work.yaml", "../work", 1)} {
		if _, d := Parse([]byte(bad)); len(d) == 0 {
			t.Errorf("accepted invalid grouped manifest %s", bad)
		}
	}
}
