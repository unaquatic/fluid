package render

import (
	"testing"
	"time"

	"github.com/unaquatic/fluid/buffer"
)

// paintedAt returns a renderable that the last frame shows at the given
// geometry, unchanged since.
func paintedAt(x, y, w, h int) *BaseRenderable {
	r := NewBaseRenderable()
	r.SetBounds(x, y, w, h)
	r.Settle(true)
	return r
}

func TestDamage(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*BaseRenderable)
		want  buffer.Rect
	}{
		{
			name:  "clean",
			setup: func(*BaseRenderable) {},
			want:  buffer.Rect{},
		},
		{
			name:  "content changed",
			setup: func(r *BaseRenderable) { r.dirty = true },
			want:  buffer.Rect{X: 2, Y: 3, Width: 10, Height: 4},
		},
		{
			name: "moved down covers both positions",
			setup: func(r *BaseRenderable) {
				r.SetBounds(2, 9, 10, 4)
				r.dirty = true
			},
			want: buffer.Rect{X: 2, Y: 3, Width: 10, Height: 10},
		},
		{
			name: "grown covers the union",
			setup: func(r *BaseRenderable) {
				r.SetBounds(2, 3, 20, 6)
				r.dirty = true
			},
			want: buffer.Rect{X: 2, Y: 3, Width: 20, Height: 6},
		},
		{
			name:  "hidden leaves its region behind",
			setup: func(r *BaseRenderable) { r.SetVisible(false) },
			want:  buffer.Rect{X: 2, Y: 3, Width: 10, Height: 4},
		},
		{
			name:  "destroyed leaves its region behind",
			setup: func(r *BaseRenderable) { r.destroyed = true },
			want:  buffer.Rect{X: 2, Y: 3, Width: 10, Height: 4},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := paintedAt(2, 3, 10, 4)
			tt.setup(r)

			if got := r.Damage(); got != tt.want {
				t.Errorf("damage is %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestDamageAfterLayoutMove covers the gap that makes stale cells possible:
// geometry resolved from layout must dirty a renderable even when nothing asked
// for a repaint.
func TestDamageAfterLayoutMove(t *testing.T) {
	r := paintedAt(0, 0, 10, 2)
	if !r.Damage().IsEmpty() {
		t.Fatal("expected a painted renderable to start clean")
	}

	r.LayoutNode().Computed.Width = 10
	r.LayoutNode().Computed.Height = 2
	r.LayoutNode().Computed.Y = 5
	r.UpdateFromLayoutWithOffset(0, 0)

	want := buffer.Rect{X: 0, Y: 0, Width: 10, Height: 7}
	if got := r.Damage(); got != want {
		t.Errorf("damage is %+v, want %+v covering both positions", got, want)
	}
}

// TestSettle checks that settling leaves a renderable unchanged whether or not
// the frame shows it.
func TestSettle(t *testing.T) {
	moveTo := func(rect buffer.Rect) func(*BaseRenderable) {
		return func(r *BaseRenderable) {
			r.SetBounds(rect.X, rect.Y, rect.Width, rect.Height)
			r.MarkDirty()
		}
	}
	for _, tt := range []struct {
		name   string
		change func(*BaseRenderable)
		shown  bool
	}{
		{name: "repainted", change: (*BaseRenderable).MarkDirty, shown: true},
		{name: "moved", change: moveTo(buffer.Rect{X: 2, Y: 9, Width: 10, Height: 4}), shown: true},
		{name: "emptied", change: moveTo(buffer.Rect{X: 2, Y: 3, Width: 10}), shown: true},
		{name: "clipped away", change: moveTo(buffer.Rect{X: 2, Y: 90, Width: 10, Height: 4})},
		{name: "hidden", change: func(r *BaseRenderable) { r.SetGone(true) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := paintedAt(2, 3, 10, 4)
			tt.change(r)
			if r.Damage().IsEmpty() {
				t.Fatal("the change damages nothing")
			}

			r.Settle(tt.shown)

			if got := r.Damage(); !got.IsEmpty() {
				t.Errorf("damage is %+v, want none", got)
			}
			if r.IsDirty() || r.ChildDirty() {
				t.Errorf("dirty = %v, child dirty = %v, want neither", r.IsDirty(), r.ChildDirty())
			}
		})
	}
}

// TestSettleHiddenForgetsDescendants checks that a descendant of a renderable
// the frame did not show damages only where it is once it is shown again.
func TestSettleHiddenForgetsDescendants(t *testing.T) {
	r, child := paintedAt(2, 3, 10, 4), paintedAt(2, 3, 10, 1)
	r.Add(child)
	child.Settle(true)

	r.Settle(false)
	child.SetBounds(2, 20, 10, 1)

	if got, want := child.Damage(), child.Rect(); got != want {
		t.Errorf("damage is %+v, want %+v", got, want)
	}
}

// TestRenderKeepsRequests checks that a repaint requested while a renderable
// draws is kept for the next frame.
func TestRenderKeepsRequests(t *testing.T) {
	r := paintedAt(1, 1, 4, 2)
	r.RenderAfterHook = func(*buffer.Buffer, time.Duration) { r.RequestRender() }

	r.Render(buffer.New(10, 10), 0)

	if got, want := r.Damage(), r.Rect(); got != want {
		t.Errorf("damage is %+v, want %+v", got, want)
	}
}

// TestOffsetsMarkWhatTheyMove checks that setting an offset marks the child it
// moves for repainting, and only when the offset changes.
func TestOffsetsMarkWhatTheyMove(t *testing.T) {
	r, child := paintedAt(0, 0, 10, 4), paintedAt(0, 0, 10, 1)
	r.Add(child)
	for _, tt := range []struct {
		name string
		set  func(int)
	}{
		{name: "translate x", set: r.SetTranslateX},
		{name: "translate y", set: r.SetTranslateY},
		{name: "sticky x", set: child.SetStickyOffsetX},
		{name: "sticky y", set: child.SetStickyOffsetY},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, step := range []struct {
				offset int
				marked bool
			}{{0, false}, {2, true}, {2, false}, {0, true}} {
				r.Settle(true)
				child.Settle(true)

				tt.set(step.offset)

				if got := child.IsDirty() && r.ChildDirty(); got != step.marked {
					t.Errorf("offset %d: child marked = %v, want %v", step.offset, got, step.marked)
				}
			}
		})
	}
}
