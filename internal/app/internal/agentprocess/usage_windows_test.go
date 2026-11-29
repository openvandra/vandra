package agentprocess

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestMeasureSeesThisProcess(t *testing.T) {
	got, err := Measure(context.Background(), []int{os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	u := got[os.Getpid()]
	if u.RSS == 0 || u.Processes == 0 || time.Since(u.Started) > time.Hour || time.Since(u.Started) < 0 {
		t.Fatalf("measured %+v", u)
	}
}

func TestMeasureStopsWhenGivenUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Measure(ctx, []int{os.Getpid()}); err == nil {
		t.Fatal("measured once given up")
	}
}
