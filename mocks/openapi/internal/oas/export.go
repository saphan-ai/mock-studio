package oas

// Root returns the document as it was read: maps, slices, strings, float64 and bool. It is read-only; a
// tool that describes the document (the skill generator) walks it and must not change it.
func (d *Document) Root() any { return d.root }

// Deref follows a chain of local $ref objects from node and returns what it ends at. A node that is
// not a reference, or whose reference cannot be followed, is returned unchanged.
func (d *Document) Deref(node any) any {
	out, _, err := deref(d.root, node, nil)
	if err != nil {
		return node
	}
	return out
}
