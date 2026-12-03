package update

import (
	"encoding/json"
	"testing"
)

func TestParseVersion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in   string
		want Version
		ok   bool
	}{
		{"3.6.0", Version{3, 6, 0}, true},
		{"v3.6.0", Version{3, 6, 0}, true},
		{"0.0.0", Version{0, 0, 0}, true},
		{"10.20.300", Version{10, 20, 300}, true},
		{"dev", Version{}, false},
		{"", Version{}, false},
		{"3.6", Version{}, false},
		{"3.6.0.1", Version{}, false},
		{"03.6.0", Version{}, false},
		{"3.6.0-rc.1", Version{}, false},
		{"+3.6.0", Version{}, false},
		{"3.-6.0", Version{}, false},
		{"v3.6.0 ", Version{}, false},
		{"1234567890.0.0", Version{}, false},
	} {
		t.Run(tc.in, func(t *testing.T) {
			got, err := ParseVersion(tc.in)
			if (err == nil) != tc.ok || got != tc.want {
				t.Fatalf("ParseVersion(%q) = %v, %v; want %v, ok=%v", tc.in, got, err, tc.want, tc.ok)
			}
		})
	}
}

func TestVersionCompareOrdersByNumberNotText(t *testing.T) {
	t.Parallel()
	order := []string{"2.11.0", "3.0.0", "3.0.1", "3.2.0", "3.10.0", "10.0.0"}
	for i := range order {
		for j := range order {
			a, _ := ParseVersion(order[i])
			b, _ := ParseVersion(order[j])
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := a.Compare(b); got != want {
				t.Errorf("%s vs %s = %d, want %d", a, b, got, want)
			}
		}
	}
}

func TestVersionJSONRoundTrip(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(Release{Version: Version{3, 6, 1}})
	if err != nil {
		t.Fatal(err)
	}
	var r Release
	if err := json.Unmarshal(data, &r); err != nil || r.Version != (Version{3, 6, 1}) {
		t.Fatalf("%s read back as %v, %v", data, r.Version, err)
	}
	if err := json.Unmarshal([]byte(`{"version":"dev"}`), &r); err == nil {
		t.Fatal("a version that is not one read without an error")
	}
}
