package browser

import (
	"context"
	"testing"
	"time"
)

// A press, moves and a release drag on the page as a person's mouse does:
// what a script follows by its moves, and what the page lets be dragged.
func TestAPressedMouseDrags(t *testing.T) {
	b := launched(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	page := `data:text/html,<div id=s style="position:absolute;left:0;top:0;width:300px;height:100px"></div>` +
		`<div id=d draggable=true style="position:absolute;left:0;top:150px;width:50px;height:50px">x</div>` +
		`<div id=z style="position:absolute;left:200px;top:150px;width:100px;height:100px"></div>` +
		`<script>window.got=[];` +
		`s.onmousemove=e=>{if(e.buttons===1&&e.button===0)got.push("moved")};` +
		`d.ondragstart=e=>e.dataTransfer.setData("text/plain","x");` +
		`z.ondragover=e=>e.preventDefault();z.ondrop=e=>{e.preventDefault();got.push("dropped")}</script>`
	p, err := b.NewPage(ctx, page, func(Event) {}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetViewport(ctx, Viewport{Width: 400, Height: 300, Scale: 1}); err != nil {
		t.Fatal(err)
	}
	// As a viewer's input comes: a move says the buttons held, not one.
	drag := func(from, to [2]float64) {
		t.Helper()
		ms := []Mouse{{Type: "mouseMoved", X: from[0], Y: from[1], Button: "none"}, {Type: "mousePressed", X: from[0], Y: from[1], Button: "left", Buttons: 1, Clicks: 1}}
		for i := 1; i <= 5; i++ {
			f := float64(i) / 5
			ms = append(ms, Mouse{Type: "mouseMoved", X: from[0] + (to[0]-from[0])*f, Y: from[1] + (to[1]-from[1])*f, Button: "none", Buttons: 1})
		}
		ms = append(ms, Mouse{Type: "mouseReleased", X: to[0], Y: to[1], Button: "left", Clicks: 1})
		for _, m := range ms {
			if err := p.Mouse(ctx, m); err != nil {
				t.Fatal(err)
			}
		}
	}
	drag([2]float64{20, 50}, [2]float64{120, 50})
	drag([2]float64{25, 175}, [2]float64{250, 200})
	var got []string
	for {
		if err := p.Evaluate(ctx, `window.got.filter((v,i,a)=>a.indexOf(v)===i)`, &got); err != nil {
			t.Fatal(err)
		}
		if len(got) == 2 || ctx.Err() != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(got) != 2 {
		t.Fatalf("the page saw %v", got)
	}
}
