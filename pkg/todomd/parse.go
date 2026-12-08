package todomd

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Status is the board state of one task. The markers are GFM task-list
// markers, so the file stays valid markdown for every other reader.
type Status string

const (
	StatusOpen      Status = "open"
	StatusDoing     Status = "doing"
	StatusBlocked   Status = "blocked"
	StatusReview    Status = "review"
	StatusDone      Status = "done"
	StatusCancelled Status = "cancelled"
)

// Statuses is the board order, matching TODO_STATUSES in the frontend:
// Review leads, Done is near the end, and Cancelled sits after it — a terminal
// state like Done, but recording the intent not to do the work. The view-order
// toggle and the default filter read the same list.
var Statuses = []Status{
	StatusReview, StatusBlocked, StatusDoing, StatusOpen, StatusDone, StatusCancelled,
}

// markerFor is the byte a status writes inside `[ ]`. Statuses not listed here
// would fall back to StatusOpen, so the mapping is exhaustive on purpose.
var markerFor = map[Status]byte{
	StatusOpen:      ' ',
	StatusDoing:     '/',
	StatusBlocked:   '!',
	StatusReview:    '>',
	StatusDone:      'x',
	StatusCancelled: '-',
}

// MarkerByte returns the file byte for a status. Unknown statuses write an
// open marker rather than corrupting the line with an invented symbol.
func (s Status) MarkerByte() byte {
	if b, ok := markerFor[s]; ok {
		return b
	}
	return ' '
}

// statusFor maps a marker byte back to a status. `[-]` is Cancelled — GFM does
// not produce it, so it only comes from the line scan, which accepts the whole
// vocabulary. Any other marker is shown as Open and is left alone until the
// user picks a status.
func statusFor(marker byte) Status {
	switch marker {
	case '/':
		return StatusDoing
	case '!':
		return StatusBlocked
	case '>':
		return StatusReview
	case '-':
		return StatusCancelled
	case 'x', 'X':
		return StatusDone
	default:
		return StatusOpen
	}
}

// Item is one task-list item as the board shows it, plus the byte spans the
// writer needs to touch only that item.
type Item struct {
	// ID is "<rawStart>-<sha256(raw item)[:8]>": stable for one version of the
	// file, and it disambiguates two identical tickets.
	ID string `json:"id"`
	// Ordinal is the 1-based position of the task in file order; it is the
	// ticket number (#05) the card shows.
	Ordinal int `json:"ordinal"`
	// Line is the 1-based line number of the item's first line.
	Line int `json:"line"`
	// Status is derived from the marker byte.
	Status Status `json:"status"`
	// Marker is the raw byte inside the brackets, preserved until the user
	// changes the status.
	Marker byte `json:"-"`
	// Text is the first line after the marker, without the leading separator
	// space or trailing whitespace. Inline markdown is kept as written.
	Text string `json:"text"`
	// Byte spans into the original UTF-8 document. They are the writer's
	// contract: only these ranges are ever replaced.
	RawStart, RawEnd       int `json:"-"`
	LineStart, LineEnd     int `json:"-"`
	MarkerStart, MarkerEnd int `json:"-"`
	TextStart, TextEnd     int `json:"-"`
	// Prefix is the indentation/blockquote run before the bullet, Bullet is the
	// list marker. A create appends with the last task's prefix+bullet so a new
	// ticket lands in the same list.
	Prefix string `json:"-"`
	Bullet string `json:"-"`
}

// Parser reads task items out of markdown with the vendored lutez module.
type Parser struct {
	lutez *Lutez
	mu    sync.Mutex
}

// NewParser compiles the embedded module. An error means the vendored build is
// unusable, which the caller reports as a 503 rather than an empty board.
func NewParser(ctx context.Context) (*Parser, error) {
	l, err := NewLutez(ctx)
	if err != nil {
		return nil, err
	}
	return &Parser{lutez: l}, nil
}

// Close releases the runtime.
func (p *Parser) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lutez == nil {
		return nil
	}
	err := p.lutez.Close()
	p.lutez = nil
	return err
}

// taskLine matches one task-list line: optional indentation/blockquote run,
// a bullet, whitespace, the brackets with a marker byte, then the text. Only
// the marker characters the vocabulary understands are accepted, so a line
// like `- [z] nope` is left to the caller to treat as ordinary prose.
var taskLineRE = regexp.MustCompile(`^(\s*(?:>\s*)*)([-+*]|\d+[.)])([ \t]+)\[([ xX/>!-])\]`)

// Tasks parses md and returns its task-list items in file order.
func (p *Parser) Tasks(ctx context.Context, md []byte) ([]Item, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lutez == nil {
		return nil, fmt.Errorf("todomd: parser closed")
	}
	ast, err := p.lutez.Parse(ctx, md)
	if err != nil {
		return nil, err
	}
	return Extract(md, ast)
}

// Extract turns a wire-format AST into task items. It is separate from Parser
// so the decoder can be tested against recorded documents without wasm.
//
// The AST decides which *list items* exist — prose and text inside a fenced
// code block never become NodeListItem nodes, which is what keeps
// `// - [ ] not a task` out of the board. The marker vocabulary is wider than
// GFM's (`[ ]`/`[x]`): GFM only produces a NodeTaskListItemMarker for those
// two, while this feature uses `[/]`, `[!]` and `[>]` as well. So the marker
// itself comes from the plan's narrow line scan over the item's first line,
// cross-checked against the AST when GFM did recognise one.
func Extract(md, ast []byte) ([]Item, error) {
	doc, err := decodeAST(ast)
	if err != nil {
		return nil, err
	}
	if doc == nil || len(doc.nodes) == 0 {
		return nil, nil
	}

	items := make([]Item, 0, len(doc.nodes))
	for i := range doc.nodes {
		n := doc.nodes[i]
		if n.typ != nodeListItem {
			continue
		}
		// Only list items inside a list: a stray NodeListItem whose parent is
		// something else is not a bullet line.
		if n.parent >= uint32(len(doc.nodes)) || doc.nodes[n.parent].typ != nodeList {
			continue
		}
		if int(n.rawEnd) > len(md) || n.rawStart > n.rawEnd {
			continue
		}
		item, ok := extractItem(md, doc, int(n.rawStart), int(n.rawEnd), uint32(i))
		if !ok {
			continue
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, nil
	}

	sort.SliceStable(items, func(i, j int) bool { return items[i].RawStart < items[j].RawStart })
	for i := range items {
		items[i].Ordinal = i + 1
		items[i].ID = itemID(md[items[i].RawStart:items[i].RawEnd], items[i].RawStart)
		items[i].Line = 1 + strings.Count(string(md[:items[i].RawStart]), "\n")
	}
	return items, nil
}

// taskMarkerIn walks an item's descendants for the GFM marker node. GFM only
// emits one for `[ ]`/`[x]`; absence is normal for the extended vocabulary and
// is not an error.
func (d *wireDoc) taskMarkerIn(itemIdx uint32) (uint32, bool) {
	queue := []uint32{d.nodes[itemIdx].firstChild}
	for len(queue) > 0 {
		idx := queue[0]
		queue = queue[1:]
		if idx == nullNode || idx >= uint32(len(d.nodes)) {
			continue
		}
		if d.nodes[idx].typ == nodeTaskMarker {
			return idx, true
		}
		queue = append(queue, d.nodes[idx].firstChild, d.nodes[idx].next)
	}
	return 0, false
}

// extractItem locates the marker and text spans inside one list item's raw
// span. It returns false when the first line does not look like a task, which
// means the AST and the source disagree and the item must not be editable.
func extractItem(md []byte, doc *wireDoc, rawStart, rawEnd int, itemIdx uint32) (Item, bool) {
	if rawStart < 0 || rawEnd > len(md) || rawStart >= rawEnd {
		return Item{}, false
	}
	item := Item{RawStart: rawStart, RawEnd: rawEnd}

	lineEnd := rawStart
	for lineEnd < rawEnd && md[lineEnd] != '\n' {
		lineEnd++
	}
	// The item's raw span may start at the bullet rather than at the start of
	// the line, so the scan begins at the real line start: that is what the
	// prefix/indentation group in taskLineRE is for, and it is also the range a
	// delete has to remove to avoid leaving `> ` or spaces behind.
	lineStart := rawStart
	for lineStart > 0 && md[lineStart-1] != '\n' {
		lineStart--
	}
	// lutez strips a leading UTF-8 BOM by default, so the first line starts
	// three bytes in; skipping it keeps the scan aligned without rewriting the
	// caller's bytes.
	scanStart := lineStart
	if scanStart == 0 && len(md) >= 3 && md[0] == 0xEF && md[1] == 0xBB && md[2] == 0xBF {
		scanStart = 3
	}
	item.LineStart, item.LineEnd = lineStart, lineEnd
	rawStart = scanStart
	line := strings.TrimSuffix(string(md[rawStart:lineEnd]), "\r")

	m := taskLineRE.FindStringSubmatchIndex(line)
	if m == nil {
		return Item{}, false
	}
	// m[8], m[9] is the marker byte's range within the line.
	markerStart := rawStart + m[8]
	markerEnd := rawStart + m[9]
	if markerEnd > rawEnd {
		return Item{}, false
	}
	sourceMarker := md[markerStart]

	// When GFM did recognise the marker it stores the same byte; a disagreement
	// means the line scan and the parser saw different things, so refuse to
	// edit a span the parser did not describe.
	if markerNode, ok := doc.taskMarkerIn(itemIdx); ok {
		if astMarker, ok := doc.markerByte(markerNode); ok && astMarker != sourceMarker {
			return Item{}, false
		}
	}

	item.MarkerStart, item.MarkerEnd = markerStart, markerEnd
	item.Marker = sourceMarker
	item.Status = statusFor(sourceMarker)

	// Prefix and bullet, kept so a create appends into the same list.
	item.Prefix = line[m[2]:m[3]]
	item.Bullet = line[m[4]:m[5]]

	// Text: everything after the closing bracket, skipping the separator space
	// and stopping before trailing whitespace so hard breaks survive an edit.
	bracketClose := markerEnd + 1
	if bracketClose > lineEnd {
		return Item{}, false
	}
	textStart := bracketClose
	for textStart < lineEnd && (md[textStart] == ' ' || md[textStart] == '\t') {
		textStart++
	}
	textEnd := lineEnd
	for textEnd > textStart && (md[textEnd-1] == ' ' || md[textEnd-1] == '\t' || md[textEnd-1] == '\r') {
		textEnd--
	}
	item.TextStart, item.TextEnd = textStart, textEnd
	item.Text = string(md[textStart:textEnd])
	return item, true
}

// itemID derives the stable id of an item from its bytes and position.
func itemID(raw []byte, offset int) string {
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%d-%x", offset, sum[:4])
}

// Find returns the item with the given id, or false.
func Find(items []Item, id string) (Item, bool) {
	for _, it := range items {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

// OrdinalNumber formats the ticket number a card shows.
func OrdinalNumber(ordinal int) string { return fmt.Sprintf("#%02d", ordinal) }
