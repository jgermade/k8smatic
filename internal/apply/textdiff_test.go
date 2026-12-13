package apply

import (
	"strings"
	"testing"
)

func TestUnifiedDiff(t *testing.T) {
	if d := unifiedDiff("a", "b", "x\n", "x\n"); d != "" {
		t.Errorf("equal texts: %q", d)
	}
	a := "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n13\n14\n15\n"
	b := strings.Replace(strings.Replace(a, "2\n", "two\n", 1), "14\n", "", 1)
	want := `--- live
+++ desired
@@ -1,5 +1,5 @@
 1
-2
+two
 3
 4
 5
@@ -11,5 +11,4 @@
 11
 12
 13
-14
 15
`
	if d := unifiedDiff("live", "desired", a, b); d != want {
		t.Errorf("diff:\n%s\nwant:\n%s", d, want)
	}
	if d := unifiedDiff("live", "desired", "", "a: 1\n"); d != "--- live\n+++ desired\n@@ -0,0 +1 @@\n+a: 1\n" {
		t.Errorf("from empty:\n%s", d)
	}
	big := strings.Repeat("x\n", maxDiffLines+1)
	if d := unifiedDiff("a", "b", big, "y\n"); !strings.Contains(d, "too large") {
		t.Errorf("big: %s", d)
	}
}
