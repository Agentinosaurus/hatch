package device

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
)

// Use qualified names. Skip unrecognized extensions, never interpret a vendor
// element containing the same local name as an ONVIF claim.
type element struct {
	xml.StartElement
	text     strings.Builder
	children []*element
}

func document(buf []byte) (*element, error) {
	if len(buf) > maxDocument {
		return nil, ErrMalformed
	}
	d := xml.NewDecoder(bytes.NewReader(buf))
	var stack []*element
	var root *element
	for tokens := 0; tokens < 16384; tokens++ {
		token, e := d.Token()
		if e == io.EOF && root != nil && len(stack) == 0 {
			return root, nil
		}
		if e != nil {
			return nil, ErrMalformed
		}
		switch v := token.(type) {
		case xml.StartElement:
			if len(stack) >= 32 || len(v.Attr) > 32 {
				return nil, ErrMalformed
			}
			node := &element{StartElement: v.Copy()}
			if len(stack) == 0 {
				if root != nil {
					return nil, ErrMalformed
				}
				root = node
			} else {
				p := stack[len(stack)-1]
				p.children = append(p.children, node)
			}
			stack = append(stack, node)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.Directive:
			return nil, ErrMalformed
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(v)
			} else if len(bytes.TrimSpace(v)) != 0 {
				return nil, ErrMalformed
			}
		}
	}
	return nil, ErrMalformed
}

func (n *element) is(ns, name string) bool {
	return n != nil && n.Name.Space == ns && n.Name.Local == name
}
func (n *element) child(ns, name string) *element {
	if n != nil {
		for _, c := range n.children {
			if c.is(ns, name) {
				return c
			}
		}
	}
	return nil
}
func (n *element) value() string {
	if n == nil {
		return ""
	}
	return strings.TrimSpace(n.text.String())
}
func (n *element) attr(name string) string {
	if n != nil {
		for _, a := range n.Attr {
			if a.Name.Space == "" && a.Name.Local == name {
				return a.Value
			}
		}
	}
	return ""
}
func escaped(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
