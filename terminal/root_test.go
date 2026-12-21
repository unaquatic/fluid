package terminal

import (
	"testing"
	"time"

	"github.com/unaquatic/fluid/buffer"
	"github.com/unaquatic/fluid/layout"
	"github.com/unaquatic/fluid/render"
	"github.com/unaquatic/fluid/widget"
)

func TestRootRenderable_Creation(t *testing.T) {
	root := NewRootRenderable(80, 24)

	if root.ID() != "root" {
		t.Errorf("expected ID 'root', got %q", root.ID())
	}
	if root.Width() != 80 {
		t.Errorf("expected width 80, got %d", root.Width())
	}
	if root.Height() != 24 {
		t.Errorf("expected height 24, got %d", root.Height())
	}
}

func TestRootRenderable_Resize(t *testing.T) {
	root := NewRootRenderable(80, 24)
	root.Resize(120, 40)

	if root.Width() != 120 {
		t.Errorf("expected width 120, got %d", root.Width())
	}
	if root.Height() != 40 {
		t.Errorf("expected height 40, got %d", root.Height())
	}

	ln := root.LayoutNode()
	if ln.Width.Value != 120 || ln.Width.Unit != layout.UnitPoints {
		t.Errorf("expected layout width=120pts, got %v", ln.Width)
	}
	if ln.Height.Value != 40 || ln.Height.Unit != layout.UnitPoints {
		t.Errorf("expected layout height=40pts, got %v", ln.Height)
	}
}

func TestRootRenderable_RenderPipeline(t *testing.T) {
	root := NewRootRenderable(80, 24)

	hitGrid := NewHitGrid(80, 24)
	root.SetHost(&mockHost{hitGrid: hitGrid})

	// Add one fixed-size child to exercise layout and rendering.
	child := render.NewBaseRenderable(
		render.WithID("child"),
		render.WithWidth(layout.Points(20)),
		render.WithHeight(layout.Points(5)),
	)
	root.Add(child)

	buf := buffer.New(80, 24)
	root.Render(buf, 16*time.Millisecond)

	// Rendering synchronizes the child's computed geometry.
	if child.Width() != 20 {
		t.Errorf("expected child width=20, got %d", child.Width())
	}
	if child.Height() != 5 {
		t.Errorf("expected child height=5, got %d", child.Height())
	}
}

func TestRootRenderable_LifecyclePass(t *testing.T) {
	root := NewRootRenderable(80, 24)
	root.SetHost(&mockHost{hitGrid: NewHitGrid(80, 24)})

	lifecycleCalled := false
	root.AddLifecyclePass(func() { lifecycleCalled = true })

	buf := buffer.New(80, 24)
	root.Render(buf, 16*time.Millisecond)

	if !lifecycleCalled {
		t.Error("expected the lifecycle pass to run")
	}
}

func TestRootRenderable_RemoveLifecyclePass(t *testing.T) {
	root := NewRootRenderable(80, 24)
	root.SetHost(&mockHost{hitGrid: NewHitGrid(80, 24)})

	lifecycleCalled := false
	remove := root.AddLifecyclePass(func() { lifecycleCalled = true })
	remove()

	buf := buffer.New(80, 24)
	root.Render(buf, 16*time.Millisecond)

	if lifecycleCalled {
		t.Error("expected a removed lifecycle pass not to run")
	}
}

func TestRootRenderable_ScissorForOverflowHidden(t *testing.T) {
	root := NewRootRenderable(80, 24)
	root.SetHost(&mockHost{hitGrid: NewHitGrid(80, 24)})

	container := render.NewBaseRenderable(
		render.WithID("container"),
		render.WithWidth(layout.Points(40)),
		render.WithHeight(layout.Points(10)),
		render.WithOverflow(layout.OverflowHidden),
	)
	root.Add(container)

	commands := root.updateLayout()

	// A clipping container surrounds its child commands with scissor operations.
	hasPush := false
	hasPop := false
	for _, cmd := range commands {
		if cmd.Action == drawPushScissor {
			hasPush = true
		}
		if cmd.Action == drawPopScissor {
			hasPop = true
		}
	}

	if !hasPush {
		t.Error("expected pushScissorRect command for overflow:hidden")
	}
	if !hasPop {
		t.Error("expected popScissorRect command for overflow:hidden")
	}
}

func TestRootRenderable_ChildrenOrder(t *testing.T) {
	root := NewRootRenderable(80, 24)

	a := render.NewBaseRenderable(render.WithID("a"), render.WithWidth(layout.Points(10)), render.WithHeight(layout.Points(5)))
	b := render.NewBaseRenderable(render.WithID("b"), render.WithWidth(layout.Points(10)), render.WithHeight(layout.Points(5)))
	c := render.NewBaseRenderable(render.WithID("c"), render.WithWidth(layout.Points(10)), render.WithHeight(layout.Points(5)))
	root.Add(a)
	root.Add(b)
	root.Add(c)

	root.CalculateLayout()
	commands := root.updateLayout()

	var renderOrder []string
	for _, cmd := range commands {
		if cmd.Action == drawRender && cmd.Target != nil {
			id := cmd.Target.ID()
			if id == "a" || id == "b" || id == "c" {
				renderOrder = append(renderOrder, id)
			}
		}
	}

	// Child render commands preserve insertion order.
	if len(renderOrder) != 3 {
		t.Fatalf("expected 3 render commands for children, got %d: %v", len(renderOrder), renderOrder)
	}
	if renderOrder[0] != "a" || renderOrder[1] != "b" || renderOrder[2] != "c" {
		t.Errorf("expected render order [a, b, c], got %v", renderOrder)
	}
}

func TestRootRenderable_InvisibleChildSkipped(t *testing.T) {
	root := NewRootRenderable(80, 24)

	child := render.NewBaseRenderable(render.WithID("hidden"), render.WithVisible(false))
	root.Add(child)

	root.CalculateLayout()
	commands := root.updateLayout()

	for _, cmd := range commands {
		if cmd.Action == drawRender && cmd.Target != nil && cmd.Target.ID() == "hidden" {
			t.Error("expected invisible child to be skipped in render commands")
		}
	}
}

func TestRootRenderable_HitGridRebuilt(t *testing.T) {
	root := NewRootRenderable(80, 24)
	hitGrid := NewHitGrid(80, 24)
	root.SetHost(&mockHost{hitGrid: hitGrid})

	child := render.NewBaseRenderable(
		render.WithID("clickable"),
		render.WithWidth(layout.Points(20)),
		render.WithHeight(layout.Points(5)),
	)
	root.Add(child)

	buf := buffer.New(80, 24)
	root.Render(buf, 16*time.Millisecond)

	// Rendering registers the child at its synchronized position.
	id := hitGrid.Check(child.X(), child.Y())
	if id == 0 {
		t.Error("expected child to be registered in hit grid after render")
	}
}

// TestSyncPositions_LayoutAlone checks that an inline frame resolves every
// visible renderable where layout put it after a change that moves
// renderables without marking any for repainting.
func TestSyncPositions_LayoutAlone(t *testing.T) {
	tests := []struct {
		name   string
		change func(r *Renderer, b, inner *widget.Box)
	}{
		{
			name:   "root width",
			change: func(r *Renderer, _, _ *widget.Box) { r.processResize(30, testTermHeight) },
		},
		{
			name: "height set on a layout node",
			change: func(_ *Renderer, b, _ *widget.Box) {
				b.LayoutNode().Height = layout.Points(5)
				b.LayoutNode().MarkDirty()
			},
		},
		{
			name:   "row removed",
			change: func(r *Renderer, b, _ *widget.Box) { r.root.Remove(b.ID()) },
		},
		{
			name: "height set on a layout node in a box of fixed height",
			change: func(_ *Renderer, _, inner *widget.Box) {
				inner.LayoutNode().Height = layout.Points(4)
				inner.LayoutNode().MarkDirty()
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newInlineTestRenderer()
			row := func(id string, rows int) *widget.Box {
				return widget.NewBox(widget.BoxWithID(id), widget.BoxWithLayout(
					layout.WithHeight(layout.Points(rows)), layout.WithFlexShrink(0)))
			}
			b, inner := row("b", 2), row("inner", 2)
			// The box keeps its rows whatever inner takes, so that a change
			// to inner moves the row under it alone.
			fixed := widget.NewBox(widget.BoxWithID("fixed"),
				widget.BoxWithLayout(layout.WithHeight(layout.Points(10)), layout.WithFlexShrink(0),
					layout.WithFlexDirection(layout.DirectionColumn)),
				widget.Children(inner, row("under", 2)))
			for _, child := range []render.Renderable{row("a", 2), b, row("c", 2), fixed} {
				r.root.Add(child)
			}
			r.renderInlineFrame()

			tt.change(r, b, inner)
			r.renderInlineFrame()

			var check func(n render.Renderable)
			check = func(n render.Renderable) {
				if n.IsDestroyed() || !n.Visible() {
					return
				}
				c := n.LayoutNode().Computed
				if got, want := n.Rect(), (buffer.Rect{X: c.X, Y: c.Y, Width: c.Width, Height: c.Height}); got != want {
					t.Errorf("%s is at %v, laid out at %v", n.ID(), got, want)
				}
				for _, child := range n.ChildrenRaw() {
					check(child)
				}
			}
			for _, child := range r.root.ChildrenRaw() {
				check(child)
			}
		})
	}
}
