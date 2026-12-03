package todomd

import "testing"

func ticket(id string, ordinal int) Item { return Item{ID: id, Ordinal: ordinal} }

// An update changes the ticket's bytes, so its id changes; the client needs the
// new one to re-key whatever it was still typing.
func TestRemapAfterUpdate(t *testing.T) {
	before := []Item{ticket("10-a", 1), ticket("20-b", 2)}
	after := []Item{ticket("10-a2", 1), ticket("20-b2", 2)}

	got := RemapIDs(before, after, nil)
	want := map[string]string{"10-a": "10-a2", "20-b": "20-b2"}
	if len(got) != len(want) {
		t.Fatalf("remap = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("remap[%q] = %q, want %q", k, got[k], v)
		}
	}
}

// Nothing changed means no mapping at all: an absent id is "unchanged".
func TestRemapUnchanged(t *testing.T) {
	items := []Item{ticket("10-a", 1)}
	if got := RemapIDs(items, items, nil); got != nil {
		t.Errorf("remap = %v, want nil", got)
	}
	if got := RemapIDs(nil, items, nil); got != nil {
		t.Errorf("empty before: remap = %v, want nil", got)
	}
	if got := RemapIDs(items, nil, nil); got != nil {
		t.Errorf("empty after: remap = %v, want nil", got)
	}
}

// A delete shifts every later ticket's position, so their ids move down by one.
func TestRemapAfterDelete(t *testing.T) {
	before := []Item{ticket("1-a", 1), ticket("2-b", 2), ticket("3-c", 3)}
	after := []Item{ticket("1-a2", 1), ticket("3-c2", 2)}

	got := RemapIDs(before, after, []string{"2-b"})
	if len(got) != 2 {
		t.Fatalf("remap = %v, want two entries", got)
	}
	if got["1-a"] != "1-a2" {
		t.Errorf("first ticket: %q", got["1-a"])
	}
	if got["3-c"] != "3-c2" {
		t.Errorf("shifted ticket: %q, want the id it moved to", got["3-c"])
	}
	if _, ok := got["2-b"]; ok {
		t.Error("a deleted ticket must be absent, not mapped")
	}
}

// Deleting the first ticket shifts everything after it.
func TestRemapAfterDeletingTheFirst(t *testing.T) {
	before := []Item{ticket("1-a", 1), ticket("2-b", 2), ticket("3-c", 3)}
	after := []Item{ticket("2-b2", 1), ticket("3-c2", 2)}

	got := RemapIDs(before, after, []string{"1-a"})
	if got["2-b"] != "2-b2" || got["3-c"] != "3-c2" {
		t.Errorf("remap = %v", got)
	}
	if _, ok := got["1-a"]; ok {
		t.Error("the deleted ticket must be absent")
	}
}

// Creates are appended, so nothing that already existed moves.
func TestRemapAfterCreate(t *testing.T) {
	before := []Item{ticket("1-a", 1)}
	after := []Item{ticket("1-a", 1), ticket("2-new", 2)}
	if got := RemapIDs(before, after, nil); got != nil {
		t.Errorf("remap = %v, want nil after an append", got)
	}
}
