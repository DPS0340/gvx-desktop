package recipes

import "testing"

func TestK3sChangeOf(t *testing.T) {
	img := func(tag string) string { return K3sImageRepo + ":" + tag }
	cases := []struct {
		from, to string
		want     K3sChange
	}{
		{img("v1.31.4-k3s1"), img("v1.31.4-k3s1"), K3sSame},
		{img("v1.31.4-k3s1"), "docker.io/" + img("v1.31.4-k3s1"), K3sSame},
		{img("v1.31.4-k3s1"), img("v1.31.9-k3s1"), K3sPatch},
		{img("v1.31.4-k3s1"), img("v1.31.4-k3s2"), K3sPatch},
		{img("v1.31.4-k3s1"), img("v1.32.0-k3s1"), K3sMinor},
		{img("v1.31.4-k3s1"), img("v1.33.1-k3s1"), K3sSkip},
		{img("v1.31.4-k3s1"), img("v2.0.0-k3s1"), K3sSkip},
		{img("v1.31.4-k3s1"), img("v1.31.2-k3s1"), K3sDowngrade},
		{img("v1.31.4-k3s1"), img("v1.30.8-k3s1"), K3sDowngrade},
		{img("v1.31.4-k3s1"), "example.com/k3s:custom", K3sUnknown},
	}
	for _, c := range cases {
		if got := K3sChangeOf(c.from, c.to); got != c.want {
			t.Errorf("%s to %s: %d, want %d", c.from, c.to, got, c.want)
		}
	}
	if got := K3sMinorOf(img("v1.32.9-k3s1")); got != "1.32" {
		t.Errorf("the minor version: %q", got)
	}
	if got := K3sMinorOf("example.com/k3s:custom"); got != "" {
		t.Errorf("the minor version of no release: %q", got)
	}
}
