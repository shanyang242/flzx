package portrange

import (
	"reflect"
	"testing"
)

func TestCommonPorts(t *testing.T) {
	a := Parse("31000-31010, 30000-30010,30009-30015,31011")
	if a.Contains(30500) || !a.Contains(31011) {
		t.Fatal(a)
	}
	got := a.Intersect(Parse("30005-31000,31010-32000"))
	want := Ranges{{30005, 30015}, {31000, 31000}, {31010, 31011}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := a.Intersect(Parse("32000")); got == nil || len(got) != 0 {
		t.Fatalf("expected empty range list, got %#v", got)
	}
	if got := Parse(" 30000-30010, , 31000, "); !reflect.DeepEqual(got, Ranges{{30000, 30010}, {31000, 31000}}) {
		t.Fatalf("empty segments should be ignored, got %#v", got)
	}
	for _, invalid := range []string{",", " , , ", "0", "65536", "100-99", "80-99999999", "1-2-3", "not-a-port"} {
		if len(Parse(invalid)) != 0 {
			t.Errorf("accepted %q", invalid)
		}
	}
}
