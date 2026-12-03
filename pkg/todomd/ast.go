package todomd

import (
	"encoding/binary"
	"fmt"
)

// The wire format lutez emits (doc/WIRE_FORMAT.md, format v2): a 40-byte
// header, then node records of a fixed stride, then the extras/input/pool/
// source-map sections. Only what the task extractor needs is read, but every
// offset is bounds-checked first: this buffer came out of a wasm module and a
// bad read must fail, never panic.

const (
	wireHeaderSize = 40
	wireNodeSize   = 56
	wireMagic      = "LUTEAST1"
	nullNode       = 0xFFFFFFFF
)

// Upstream node types the extractor cares about. The numbers are frozen by
// lutez's AST schema and are never renumbered.
const (
	nodeDocument        = 0
	nodeList            = 7
	nodeListItem        = 8
	nodeTaskMarker      = 100
	taskMarkerExtOffset = 0 // ext blob: u8 marker byte
)

// node is one wire record, reduced to the fields the extractor uses.
type node struct {
	typ        uint16
	flags      uint16
	parent     uint32
	firstChild uint32
	next       uint32
	rawStart   uint32
	rawEnd     uint32
	extRef     uint32
	extLen     uint32
}

type wireDoc struct {
	nodes  []node
	extras []byte
	// input is the normalized document; the extractor prefers raw spans, but
	// the pool is what tokens point at, so it is kept for completeness.
	extrasOff int
}

func decodeAST(data []byte) (*wireDoc, error) {
	if len(data) < wireHeaderSize {
		return nil, fmt.Errorf("lutez ast: %d bytes, header needs %d", len(data), wireHeaderSize)
	}
	if string(data[0:8]) != wireMagic {
		return nil, fmt.Errorf("lutez ast: bad magic %q", data[0:8])
	}
	version := binary.LittleEndian.Uint32(data[8:12])
	if version != lutezWireFormat {
		return nil, fmt.Errorf("lutez ast: format %d, this build reads %d", version, lutezWireFormat)
	}
	count := binary.LittleEndian.Uint32(data[16:20])
	stride := binary.LittleEndian.Uint32(data[20:24])
	if count == 0 {
		return nil, fmt.Errorf("lutez ast: no nodes")
	}
	if stride < wireNodeSize {
		return nil, fmt.Errorf("lutez ast: node stride %d < %d", stride, wireNodeSize)
	}
	extrasLen := binary.LittleEndian.Uint32(data[32:36])
	_ = binary.LittleEndian.Uint32(data[24:28]) // input_len
	_ = binary.LittleEndian.Uint32(data[28:32]) // pool_len
	_ = binary.LittleEndian.Uint32(data[36:40]) // map_len

	nodesOff := wireHeaderSize
	nodesBytes := uint64(count) * uint64(stride)
	if nodesBytes > uint64(len(data))-uint64(nodesOff) {
		return nil, fmt.Errorf("lutez ast: %d nodes x %d stride exceeds buffer", count, stride)
	}
	extrasOff := int(align8(uint64(nodesOff) + nodesBytes))
	if extrasOff+int(extrasLen) > len(data) {
		return nil, fmt.Errorf("lutez ast: extras section exceeds buffer")
	}

	doc := &wireDoc{nodes: make([]node, 0, count), extras: data[extrasOff : extrasOff+int(extrasLen)]}
	for i := uint32(0); i < count; i++ {
		off := int(uint64(nodesOff) + uint64(i)*uint64(stride))
		rec := data[off : off+wireNodeSize]
		doc.nodes = append(doc.nodes, node{
			typ:        binary.LittleEndian.Uint16(rec[0:2]),
			flags:      binary.LittleEndian.Uint16(rec[2:4]),
			parent:     binary.LittleEndian.Uint32(rec[4:8]),
			firstChild: binary.LittleEndian.Uint32(rec[8:12]),
			next:       binary.LittleEndian.Uint32(rec[20:24]),
			rawStart:   binary.LittleEndian.Uint32(rec[40:44]),
			rawEnd:     binary.LittleEndian.Uint32(rec[44:48]),
			extRef:     binary.LittleEndian.Uint32(rec[48:52]),
			extLen:     binary.LittleEndian.Uint32(rec[52:56]),
		})
	}
	return doc, nil
}

func align8(v uint64) uint64 { return (v + 7) &^ 7 }

// markerByte reads the task marker extension (a single u8) of a marker node.
func (d *wireDoc) markerByte(idx uint32) (byte, bool) {
	if idx >= uint32(len(d.nodes)) {
		return 0, false
	}
	n := d.nodes[idx]
	if n.typ != nodeTaskMarker || n.extLen == 0 {
		return 0, false
	}
	ref := uint64(n.extRef)
	if ref+uint64(n.extLen) > uint64(len(d.extras)) {
		return 0, false
	}
	return d.extras[ref+taskMarkerExtOffset], true
}

// enclosingListItem walks up from a marker node to the list item that owns it.
func (d *wireDoc) enclosingListItem(idx uint32) (uint32, bool) {
	for depth := 0; depth < 64; depth++ {
		if idx >= uint32(len(d.nodes)) {
			return 0, false
		}
		n := d.nodes[idx]
		if n.typ == nodeListItem {
			return idx, true
		}
		if n.parent == nullNode || n.parent == idx {
			return 0, false
		}
		idx = n.parent
	}
	return 0, false
}
