package iconfetch

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// disallowedElements are dropped wholesale, their children included:
// <script> can run code, <image> can reach another host the same way a
// top-level URL reference would — design D-11's own "no external reference"
// list.
var disallowedElements = map[string]bool{"script": true, "image": true}

// isEventHandlerAttr drops any onEVENT attribute, whatever element it sits
// on — the same "no script" rule extended to inline handlers, which a
// dropped <script> element alone does not cover.
func isEventHandlerAttr(name xml.Name) bool {
	return strings.HasPrefix(strings.ToLower(name.Local), "on")
}

// isHrefAttr names an href however it is spelled: bare href (SVG2) or a
// namespaced one (xlink:href, the pre-SVG2 form) — Local stays "href"
// either way regardless of how the decoder resolves the namespace prefix,
// which is what makes checking only Local robust.
func isHrefAttr(name xml.Name) bool {
	return strings.EqualFold(name.Local, "href")
}

// cssURLFunction matches a CSS url(...) function call. RE2 (Go's regexp)
// has no backreference, so the opening and closing quote are not required
// to match — over-matching on removal only strips more than strictly
// necessary, never less, which is the safe direction for a sanitizer.
var cssURLFunction = regexp.MustCompile(`(?i)url\(\s*['"]?([^'")]*)['"]?\s*\)`)

// stripExternalCSSURLs removes every url(...) in value whose argument is
// not a same-document fragment (#id) — D-11's "no CSS url()" is about
// reaching OUT of the document, and a fragment reference never does, the
// same reasoning sanitizeAttrs applies to href.
func stripExternalCSSURLs(value string) string {
	return cssURLFunction.ReplaceAllStringFunc(value, func(call string) string {
		m := cssURLFunction.FindStringSubmatch(call)
		if m != nil && strings.HasPrefix(strings.TrimSpace(m[1]), "#") {
			return call
		}
		return ""
	})
}

// sanitizeAttrs filters one element's attributes in place: event handlers
// dropped outright, an external href dropped (a same-document "#id"
// fragment kept, since SVG's own <use href="#shape"/> reuse pattern is not
// an external reference), and a CSS url() in whatever remains stripped
// unless it too names a fragment.
func sanitizeAttrs(attrs []xml.Attr) []xml.Attr {
	out := attrs[:0]
	for _, a := range attrs {
		if isEventHandlerAttr(a.Name) {
			continue
		}
		if isHrefAttr(a.Name) && !strings.HasPrefix(strings.TrimSpace(a.Value), "#") {
			continue
		}
		a.Value = stripExternalCSSURLs(a.Value)
		out = append(out, a)
	}
	return out
}

// SanitizeSVG rewrites a fetched SVG's own tokens, dropping every one of
// D-11's disallowed shapes before the bytes are stored or served: <script>
// and <image> elements removed whole (their children too), every onEVENT
// attribute stripped, an external href stripped (a "#fragment" kept), a CSS
// url() stripped unless it too names a fragment, and every <!DOCTYPE ...>
// directive dropped outright (Go's decoder never resolves an external
// entity from one, but dropping it removes the reference text regardless).
func SanitizeSVG(data []byte) ([]byte, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false

	var out bytes.Buffer
	enc := xml.NewEncoder(&out)

	// skipDepth counts nesting inside a disallowed element, so a nested
	// element of ANY kind inside a dropped <script> or <image> is dropped
	// with it rather than resurfacing one level up.
	skipDepth := 0
	var stack []string
	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("iconfetch: decode svg: %w", err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			continue
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			if skipDepth > 0 {
				skipDepth++
				stack = append(stack, name)
				continue
			}
			if disallowedElements[name] {
				skipDepth++
				stack = append(stack, name)
				continue
			}
			stack = append(stack, name)
			t.Attr = sanitizeAttrs(t.Attr)
			if err := enc.EncodeToken(t); err != nil {
				return nil, fmt.Errorf("iconfetch: encode svg: %w", err)
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			if skipDepth > 0 {
				skipDepth--
				continue
			}
			if err := enc.EncodeToken(t); err != nil {
				return nil, fmt.Errorf("iconfetch: encode svg: %w", err)
			}
		case xml.CharData:
			if skipDepth > 0 {
				continue
			}
			if len(stack) > 0 && stack[len(stack)-1] == "style" {
				t = xml.CharData(stripExternalCSSURLs(string(t)))
			}
			if err := enc.EncodeToken(t); err != nil {
				return nil, fmt.Errorf("iconfetch: encode svg: %w", err)
			}
		default:
			if skipDepth > 0 {
				continue
			}
			if err := enc.EncodeToken(tok); err != nil {
				return nil, fmt.Errorf("iconfetch: encode svg: %w", err)
			}
		}
	}
	if err := enc.Flush(); err != nil {
		return nil, fmt.Errorf("iconfetch: flush svg: %w", err)
	}
	return out.Bytes(), nil
}
