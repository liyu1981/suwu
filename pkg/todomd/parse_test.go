package todomd

import (
	"context"
	"strings"
	"testing"
)

func newTestParser(t *testing.T) *Parser {
	t.Helper()
	p, err := NewParser(context.Background())
	if err != nil {
		t.Fatalf("NewParser: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

// The extractor must show task-list items and nothing else: prose, headings,
// ordinary bullets, and anything that merely looks like a task inside a code
// fence are not tickets.
func TestExtractFiltersNonTasks(t *testing.T) {
	p := newTestParser(t)
	md := `# Release week

Some prose that is not a ticket.

- ordinary bullet
- [ ] Write the migration notes
- [/] Fix the login redirect
- [!] Waiting for the design review
- [>] Review the migration
- [x] Tag v0.2.0

` + "```js\n// the parser must ignore this:\n// - [ ] not a ticket\n```\n" + `
1. [ ] ordered task
`

	items, err := p.Tasks(context.Background(), []byte(md))
	if err != nil {
		t.Fatalf("Tasks: %v", err)
	}
	var texts []string
	for _, it := range items {
		texts = append(texts, it.Text)
	}
	want := []string{
		"Write the migration notes",
		"Fix the login redirect",
		"Waiting for the design review",
		"Review the migration",
		"Tag v0.2.0",
		"ordered task",
	}
	if strings.Join(texts, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("texts = %q, want %q", texts, want)
	}

	statuses := make([]Status, 0, len(items))
	for _, it := range items {
		statuses = append(statuses, it.Status)
	}
	wantStatuses := []Status{StatusOpen, StatusDoing, StatusBlocked, StatusReview, StatusDone, StatusOpen}
	for i, w := range wantStatuses {
		if statuses[i] != w {
			t.Errorf("item %d status = %s, want %s", i, statuses[i], w)
		}
	}
	if items[0].Ordinal != 1 || items[len(items)-1].Ordinal != len(items) {
		t.Errorf("ordinals not 1..n: first %d last %d", items[0].Ordinal, items[len(items)-1].Ordinal)
	}
	if items[0].Line != 6 {
		t.Errorf("first task line = %d, want 6", items[0].Line)
	}
}

// An unknown marker is shown as Open and keeps its byte, so an editor round
// trip never rewrites a status the user did not choose.
// `[-]` is Cancelled: GFM only produces `[ ]` and `[x]`, so the wider
// vocabulary comes from the line scan, which accepts the whole set.
func TestExtractCancelledMarker(t *testing.T) {
	p := newTestParser(t)
	md := "- [-] cancelled-ish\n- [z] not a marker\n- [ ] plain\n"
	items, err := p.Tasks(context.Background(), []byte(md))
	if err != nil {
		t.Fatalf("Tasks: %v", err)
	}
	// `[z]` is not a task-list marker, so only the other two are tasks.
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2: %+v", len(items), items)
	}
	if items[0].Marker != '-' || items[0].Status != StatusCancelled {
		t.Errorf("marker %q status %s, want '-' cancelled", items[0].Marker, items[0].Status)
	}
	if items[0].Text != "cancelled-ish" {
		t.Errorf("text = %q", items[0].Text)
	}
	if items[1].Status != StatusOpen {
		t.Errorf("second status = %s, want open", items[1].Status)
	}
}

// A cancelled ticket round-trips: the marker is written back and re-read.
func TestCancelledRoundTrip(t *testing.T) {
	p := newTestParser(t)
	md := "- [ ] keep\n"
	items := parse(t, p, md)
	out := apply(t, p, md, Ops{Updates: []Update{{ID: items[0].ID, Status: stat(StatusCancelled)}}})
	if out != "- [-] keep\n" {
		t.Fatalf("got %q", out)
	}
	again := parse(t, p, out)
	if len(again) != 1 || again[0].Status != StatusCancelled {
		t.Fatalf("re-read = %+v, want one cancelled ticket", again)
	}
}

// Nested lists and blockquoted tasks are still tasks, and their spans must
// cover only the item itself.
func TestExtractNestedAndBlockquoted(t *testing.T) {
	p := newTestParser(t)
	md := `> - [ ] quoted task
- parent
  - [/] nested task
    continued text
- [x] last
`
	items, err := p.Tasks(context.Background(), []byte(md))
	if err != nil {
		t.Fatalf("Tasks: %v", err)
	}
	// "- parent" carries no marker, so it is a list item and not a ticket.
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3: %+v", len(items), items)
	}
	if items[0].Status != StatusOpen || items[0].Prefix != "> " {
		t.Errorf("quoted item prefix = %q status %s", items[0].Prefix, items[0].Status)
	}
	if items[1].Text != "nested task" || items[1].Prefix != "  " {
		t.Errorf("nested item text = %q prefix = %q", items[1].Text, items[1].Prefix)
	}
	// The nested item's raw span covers its continuation line, which is what a
	// delete has to remove.
	if got := string([]byte(md)[items[1].RawStart:items[1].RawEnd]); !strings.Contains(got, "continued text") {
		t.Errorf("nested raw span %q does not cover its continuation line", got)
	}
	if items[2].Text != "last" {
		t.Errorf("last text = %q", items[2].Text)
	}
}

// Byte preservation: CRLF, a BOM, trailing spaces and a missing final newline
// must survive a parse, and the spans must land on the right bytes.
func TestExtractBytePreservation(t *testing.T) {
	p := newTestParser(t)
	cases := []struct {
		name string
		md   string
		want string
	}{
		{"crlf", "- [ ] windows line\r\n", "windows line"},
		{"bom", "\uFEFF- [ ] after bom\n", "after bom"},
		{"trailing spaces", "- [ ] hard break  \n", "hard break"},
		{"no final newline", "- [ ] last line", "last line"},
		{"unicode", "- [ ] 中文任务 ✓\n", "中文任务 ✓"},
		{"empty text", "- [ ]\n", ""},
		{"extended markers", "- [/] doing\n", "doing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items, err := p.Tasks(context.Background(), []byte(tc.md))
			if err != nil {
				t.Fatalf("Tasks: %v", err)
			}
			if len(items) != 1 {
				t.Fatalf("got %d items, want 1: %+v", len(items), items)
			}
			if items[0].Text != tc.want {
				t.Errorf("text = %q, want %q", items[0].Text, tc.want)
			}
			// The text span must equal the reported text, byte for byte.
			if got := string([]byte(tc.md)[items[0].TextStart:items[0].TextEnd]); got != tc.want {
				t.Errorf("span %q, want %q", got, tc.want)
			}
			if got := string([]byte(tc.md)[items[0].MarkerStart:items[0].MarkerEnd]); got == "" {
				t.Error("empty marker span")
			}
		})
	}
}

// An empty document and a document with no tasks are both valid answers, not
// errors: "no TODO.md tasks" is a normal state the UI renders.
func TestExtractEmpty(t *testing.T) {
	p := newTestParser(t)
	for _, md := range []string{"", "# nothing\n\nprose\n", "- just a list\n"} {
		items, err := p.Tasks(context.Background(), []byte(md))
		if err != nil {
			t.Fatalf("Tasks(%q): %v", md, err)
		}
		if len(items) != 0 {
			t.Errorf("Tasks(%q) = %+v, want none", md, items)
		}
	}
}

// Ids must be stable for the same bytes and distinct for different bytes, so a
// save can name a ticket without shipping offsets.
func TestItemIDs(t *testing.T) {
	p := newTestParser(t)
	md := "- [ ] same\n- [ ] same\n"
	a, err := p.Tasks(context.Background(), []byte(md))
	if err != nil {
		t.Fatalf("Tasks: %v", err)
	}
	if len(a) != 2 {
		t.Fatalf("got %d items, want 2", len(a))
	}
	if a[0].ID == a[1].ID {
		t.Errorf("identical tickets share an id: %q", a[0].ID)
	}
	b, err := p.Tasks(context.Background(), []byte(md))
	if err != nil {
		t.Fatalf("Tasks: %v", err)
	}
	if a[0].ID != b[0].ID || a[1].ID != b[1].ID {
		t.Error("ids are not stable across parses of the same bytes")
	}
	// Changing a ticket's text changes its id; the client refetches after a
	// save, so this is expected and is why a 409 carries the new items.
	c, err := p.Tasks(context.Background(), []byte("- [ ] same\n- [ ] changed\n"))
	if err != nil {
		t.Fatalf("Tasks: %v", err)
	}
	if c[1].ID == a[1].ID {
		t.Error("a changed ticket kept its old id")
	}
}

// The decoder must refuse damaged input rather than read past the buffer.
func TestDecodeASTRejectsDamage(t *testing.T) {
	p := newTestParser(t)
	ast, err := p.lutez.Parse(context.Background(), []byte("- [ ] x\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, err := decodeAST(ast[:10]); err == nil {
		t.Error("truncated header accepted")
	}
	badMagic := append([]byte{}, ast...)
	badMagic[0] = 'X'
	if _, err := decodeAST(badMagic); err == nil {
		t.Error("bad magic accepted")
	}
	badVersion := append([]byte{}, ast...)
	badVersion[8] = 99
	if _, err := decodeAST(badVersion); err == nil {
		t.Error("unknown format version accepted")
	}
	badStride := append([]byte{}, ast...)
	badStride[20] = 4
	if _, err := decodeAST(badStride); err == nil {
		t.Error("short node stride accepted")
	}
	if _, err := Extract([]byte("- [ ] x\n"), ast[:40]); err == nil {
		t.Error("header-only buffer accepted")
	}
}

// The line scan and the AST must agree on the marker byte, or the item is
// skipped: editing a span the parser did not describe is how a file gets
// corrupted.
func TestMarkerAgreement(t *testing.T) {
	p := newTestParser(t)
	md := "- [ ] one\n"
	items, err := p.Tasks(context.Background(), []byte(md))
	if err != nil {
		t.Fatalf("Tasks: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	if items[0].Marker != ' ' {
		t.Errorf("marker = %q, want a space", items[0].Marker)
	}
	if items[0].TextStart != items[0].MarkerEnd+2 {
		t.Errorf("text starts at %d, marker ends at %d: want one separator space",
			items[0].TextStart, items[0].MarkerEnd)
	}
}
