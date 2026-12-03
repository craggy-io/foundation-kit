package trigger_test

import (
	"encoding/json"
	"github.com/craggy-io/foundation-kit/event"
	"github.com/craggy-io/foundation-kit/trigger"
	"path/filepath"
	"testing"
	"time"
)

func TestSnapshotsDoNotAliasJournal(t *testing.T) {
	j, err := trigger.Open(t.Context(), filepath.Join(t.TempDir(), "journal.json"))
	requireSuccess(t, err)
	defer j.Close()
	b := trigger.Binding{Metadata: json.RawMessage(`{"budget":1}`), ID: "binding", Target: "work", Spec: trigger.Spec{Event: "test.created@1", Input: map[string]trigger.Mapping{"x": {Path: "data.x"}}}}
	requireSuccess(t, j.Replace(t.Context(), []trigger.Binding{b}))
	requireSuccess(t, j.Publish(t.Context(), event.Envelope{ID: "one", Source: "test", Type: b.Spec.Event, Time: time.Now().UTC(), Tracks: []string{"campaign:one"}, Data: json.RawMessage(`{"x":"hello"}`)}))
	rows := j.List("")
	rows[0].Metadata[0] = '!'
	rows[0].Input[0] = '!'
	rows[0].Event.Data[0] = '!'
	rows[0].Event.Tracks[0] = "other"
	bindings := j.Bindings("")
	bindings[0].Metadata[0] = '!'
	bindings[0].Spec.Input["x"] = trigger.Mapping{Path: "data.absent"}
	fresh := j.List("")
	if !json.Valid(fresh[0].Input) || !json.Valid(fresh[0].Event.Data) {
		t.Fatal("snapshot mutated journal payload")
	}
	if len(fresh[0].Event.Tracks) != 1 || fresh[0].Event.Tracks[0] != "campaign:one" {
		t.Fatal("snapshot mutated event provenance")
	}
	if j.Bindings("")[0].Spec.Input["x"].Path != "data.x" {
		t.Fatal("snapshot mutated binding")
	}
	b.Metadata = json.RawMessage(`{"budget":3}`)
	requireSuccess(t, j.Replace(t.Context(), []trigger.Binding{b}))
	d := j.List("")[0]
	if string(d.Metadata) != `{"budget":1}` {
		t.Fatalf("existing attempt read changed metadata: %s", d.Metadata)
	}
	requireSuccess(t, j.Transition(t.Context(), "", d.ID, "ready", "failed", "test", false))
	requireSuccess(t, j.Transition(t.Context(), "", d.ID, "failed", "ready", "", true))
	if got := string(j.List("")[0].Metadata); got != `{"budget":3}` {
		t.Fatalf("explicit retry metadata = %s", got)
	}
}
