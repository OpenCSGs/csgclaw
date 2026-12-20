package liveevent

import "testing"

func TestSlowReadersKeepLatestAndDetectGaps(t *testing.T) {
	var bus Topic[int]
	slow, fast := bus.Subscribe(), bus.Subscribe()
	defer slow.Close()
	defer fast.Close()
	replace := func(next, prev int) bool { return next > prev }
	var reuse []int
	for i := range 200 {
		bus.Publish(i, replace)
		<-fast.Ready()
		v, gap := fast.Drain(reuse)
		if gap || len(v) != 1 || v[0] != i {
			t.Fatal(i, v, gap)
		}
		reuse = v
	}
	<-slow.Ready()
	v, gap := slow.Drain(nil)
	if gap || len(v) != 1 || v[0] != 199 {
		t.Fatal(v, gap)
	}
	for i := range 70 {
		bus.Publish(70-i, replace)
	}
	<-slow.Ready()
	v, gap = slow.Drain(v)
	if !gap || v[len(v)-1] != 1 {
		t.Fatal(v, gap)
	}
	bus.Publish(200, replace)
	<-slow.Ready()
	v, gap = slow.Drain(v)
	if gap || len(v) != 1 || v[0] != 200 {
		t.Fatal(v, gap)
	}
}
