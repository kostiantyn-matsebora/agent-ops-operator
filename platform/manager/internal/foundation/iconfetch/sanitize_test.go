package iconfetch

import (
	"strings"
	"testing"
)

func mustSanitize(t *testing.T, svg string) string {
	t.Helper()
	out, err := SanitizeSVG([]byte(svg))
	if err != nil {
		t.Fatalf("SanitizeSVG: %v", err)
	}
	return string(out)
}

func TestSanitizeSVGDropsScriptElementsAndTheirChildren(t *testing.T) {
	out := mustSanitize(t, `<svg><script>alert(document.cookie)</script><path d="M0 0"/></svg>`)
	if strings.Contains(out, "script") || strings.Contains(out, "alert") {
		t.Fatalf("SanitizeSVG kept the script element: %q", out)
	}
	if !strings.Contains(out, "path") {
		t.Fatalf("SanitizeSVG dropped the legitimate path too: %q", out)
	}
}

func TestSanitizeSVGDropsNestedContentOfADisallowedElement(t *testing.T) {
	out := mustSanitize(t, `<svg><script><foreignObject><script>x</script></foreignObject></script><path d="M0 0"/></svg>`)
	if strings.Contains(out, "script") || strings.Contains(out, "foreignObject") {
		t.Fatalf("SanitizeSVG kept content nested inside the dropped script: %q", out)
	}
	if !strings.Contains(out, "path") {
		t.Fatalf("SanitizeSVG dropped the legitimate path too: %q", out)
	}
}

func TestSanitizeSVGDropsImageElements(t *testing.T) {
	out := mustSanitize(t, `<svg><image href="https://evil.test/tracker.png"/><path d="M0 0"/></svg>`)
	if strings.Contains(out, "image") || strings.Contains(out, "evil.test") {
		t.Fatalf("SanitizeSVG kept the image element: %q", out)
	}
}

func TestSanitizeSVGStripsEventHandlerAttributes(t *testing.T) {
	out := mustSanitize(t, `<svg><path onload="alert(1)" onclick="alert(2)" d="M0 0"/></svg>`)
	if strings.Contains(out, "onload") || strings.Contains(out, "onclick") || strings.Contains(out, "alert") {
		t.Fatalf("SanitizeSVG kept an event handler: %q", out)
	}
	if !strings.Contains(out, `d="M0 0"`) {
		t.Fatalf("SanitizeSVG dropped the legitimate attribute too: %q", out)
	}
}

func TestSanitizeSVGStripsAnExternalHrefButKeepsAFragment(t *testing.T) {
	out := mustSanitize(t, `<svg><defs><path id="shape" d="M0 0"/></defs><use href="#shape"/><use xlink:href="https://evil.test/x"/></svg>`)
	if strings.Contains(out, "evil.test") {
		t.Fatalf("SanitizeSVG kept the external href: %q", out)
	}
	if !strings.Contains(out, `href="#shape"`) {
		t.Fatalf("SanitizeSVG dropped the internal fragment reuse too: %q", out)
	}
}

func TestSanitizeSVGStripsAnExternalCSSURLButKeepsAFragment(t *testing.T) {
	out := mustSanitize(t, `<svg><path style="fill:url(https://evil.test/x.png)" d="M0 0"/><path style="fill:url(#gradientA)" d="M1 1"/></svg>`)
	if strings.Contains(out, "evil.test") {
		t.Fatalf("SanitizeSVG kept the external CSS url(): %q", out)
	}
	if !strings.Contains(out, "url(#gradientA)") {
		t.Fatalf("SanitizeSVG dropped the internal fragment url() too: %q", out)
	}
}

func TestSanitizeSVGStripsAnExternalCSSURLInsideAStyleElement(t *testing.T) {
	out := mustSanitize(t, `<svg><style>.a{fill:url(https://evil.test/x.png)}.b{fill:url(#gradientA)}</style><path class="a" d="M0 0"/></svg>`)
	if strings.Contains(out, "evil.test") {
		t.Fatalf("SanitizeSVG kept the external CSS url() inside <style>: %q", out)
	}
	if !strings.Contains(out, "url(#gradientA)") {
		t.Fatalf("SanitizeSVG dropped the internal fragment url() inside <style> too: %q", out)
	}
}

func TestSanitizeSVGDropsADoctypeDirective(t *testing.T) {
	out := mustSanitize(t, `<!DOCTYPE svg SYSTEM "https://evil.test/x.dtd"><svg><path d="M0 0"/></svg>`)
	if strings.Contains(out, "evil.test") || strings.Contains(out, "DOCTYPE") {
		t.Fatalf("SanitizeSVG kept the doctype directive: %q", out)
	}
}

func TestSanitizeSVGKeepsAnOrdinaryIconUnchangedInSubstance(t *testing.T) {
	out := mustSanitize(t, `<svg viewBox="0 0 24 24"><path d="M8 0 15 3.6V12.4L8 17 1 12.4V3.6Z" fill="currentColor"/></svg>`)
	if !strings.Contains(out, `viewBox="0 0 24 24"`) || !strings.Contains(out, "M8 0 15 3.6") || !strings.Contains(out, `fill="currentColor"`) {
		t.Fatalf("SanitizeSVG altered an ordinary icon's substance: %q", out)
	}
}
