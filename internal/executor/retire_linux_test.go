package executor

import (
	"fmt"
	"testing"
)

func TestRetireCompletedAttempts(t *testing.T) {
	p := &LocalProcesses{items: map[string]*localProcess{}}
	for i := 0; i < 10000; i++ {
		id := fmt.Sprint(i)
		p.items[id] = &localProcess{preparedProcess: &preparedProcess{}, ref: ProcessRef{RunID: "r", AttemptID: id, Handle: id}, snapshot: ProcessSnapshot{Reaped: true}}
		p.RetireAttempt("r", id)
	}
	if len(p.items) != 0 {
		t.Fatal("completed attempts retained")
	}
	item := &localProcess{preparedProcess: &preparedProcess{outputs: map[string]bool{"output": true}}, ref: ProcessRef{RunID: "r", AttemptID: "a", Handle: "h"}}
	p.items["h"] = item
	check := func() {
		p.RetireAttempt("r", "a")
		if p.items["h"] != item {
			t.Fatal("retired before safe release")
		}
	}
	check()
	item.snapshot.Reaped = true
	check()
	item.outputsReleased = true
	item.outputReaders = 1
	check()
	item.outputReaders = 0
	p.RetireAttempt("other", "a")
	if p.items["h"] != item {
		t.Fatal("wrong run retired")
	}
	p.RetireAttempt("r", "a")
	if len(p.items) != 0 {
		t.Fatal("released attempt retained")
	}
}
