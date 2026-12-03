package todomd

// Ticket ids carry the item's byte offset and a hash of its bytes, so editing a
// ticket changes its id. The client keeps a debounced batch of edits that may
// still be pending while a save is in flight; after the save it has to re-key
// those edits onto the ids the file now has, or a second of fast typing loses
// whatever was typed during the first write.
//
// The server is the only thing that knows the new ids, so it returns the
// mapping with the save.

// RemapIDs maps pre-batch ticket ids to the ids they carry after the batch.
//
// Only pairs that actually changed are returned; a missing id means "unchanged",
// which keeps the payload small for the common status-flip-then-keep-typing
// case... except that a status flip does change the bytes, so in practice every
// updated id appears. Ids of deleted tickets are absent, which is how the
// client learns an edit should be dropped rather than re-keyed.
//
// The mapping is derived from position: updates and creates do not move an
// item, and creates are appended, so only deletes shift ordinals.
func RemapIDs(before, after []Item, deleted []string) map[string]string {
	if len(before) == 0 || len(after) == 0 {
		return nil
	}
	removed := make(map[int]bool, len(deleted))
	for _, id := range deleted {
		for _, it := range before {
			if it.ID == id {
				removed[it.Ordinal] = true
				break
			}
		}
	}

	remap := make(map[string]string, len(before))
	for _, it := range before {
		if removed[it.Ordinal] {
			continue
		}
		shift := 0
		for ordinal := range removed {
			if ordinal < it.Ordinal {
				shift++
			}
		}
		target := it.Ordinal - shift
		if target < 1 || target > len(after) {
			continue
		}
		next := after[target-1]
		if next.ID != it.ID {
			remap[it.ID] = next.ID
		}
	}
	if len(remap) == 0 {
		return nil
	}
	return remap
}
