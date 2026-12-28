package terminal

import (
	"slices"
	"time"

	"github.com/unaquatic/fluid/buffer"
	"github.com/unaquatic/fluid/layout"
	"github.com/unaquatic/fluid/render"
)

// RootRenderable is the scene graph root. It coordinates lifecycle callbacks,
// flexbox layout, position synchronization, and ordered render commands.
type RootRenderable struct {
	*render.BaseRenderable

	lifecyclePasses []*lifecyclePass // Functions run before each layout.

	// LastFrameStats contains measurements from the most recent frame.
	LastFrameStats FrameStats
}

// NewRootRenderable returns a scene root sized to the viewport.
func NewRootRenderable(width, height int) *RootRenderable {
	r := &RootRenderable{
		BaseRenderable: render.NewBaseRenderable(render.WithID("root")),
	}

	// The root is a column that exactly fills the viewport.
	r.LayoutNode().Width = layout.Points(width)
	r.LayoutNode().Height = layout.Points(height)
	r.LayoutNode().FlexDirection = layout.DirectionColumn

	r.SetBounds(0, 0, width, height)

	return r
}

// lifecyclePass holds a function run before each layout by pointer, which
// identifies it for removal, as function values cannot be compared.
type lifecyclePass struct {
	fn func()
}

// AddLifecyclePass runs fn before each layout and returns a function that
// removes it.
func (r *RootRenderable) AddLifecyclePass(fn func()) (remove func()) {
	p := &lifecyclePass{fn: fn}
	r.lifecyclePasses = append(r.lifecyclePasses, p)
	return func() {
		// Removing from a copy leaves intact the slice that a running pass
		// ranges over.
		r.lifecyclePasses = slices.DeleteFunc(slices.Clone(r.lifecyclePasses),
			func(x *lifecyclePass) bool { return x == p })
	}
}

// Render executes these root rendering passes:
//
//  1. Run registered lifecycle callbacks.
//  2. Resolve flexbox layout.
//  3. Synchronize widget positions and run post-layout hooks.
//  4. Build and execute render and clipping commands.
func (r *RootRenderable) Render(buf *buffer.Buffer, deltaTime time.Duration) {
	prepStats := r.PrepareLayout(deltaTime)
	execStats := r.executeRender(buf, deltaTime)

	r.LastFrameStats = FrameStats{
		Lifecycle: prepStats.Lifecycle,
		Layout:    prepStats.Layout,
		Sync:      execStats.Sync,
		Commands:  execStats.Commands,
		Render:    execStats.Render,
		CmdCount:  execStats.CmdCount,
		NodeCount: execStats.NodeCount,
	}
}

// PrepareLayout runs lifecycle callbacks and computes layout. On return, each
// layout node's Computed field is current.
//
// Inline rendering calls this separately so it can derive content height before
// allocating its frame buffer.
func (r *RootRenderable) PrepareLayout(deltaTime time.Duration) FrameStats {
	t0 := time.Now()

	// Run the lifecycle passes before layout.
	for _, p := range r.lifecyclePasses {
		p.fn()
	}
	t1 := time.Now()

	r.CalculateLayout()
	t2 := time.Now()

	return FrameStats{
		Lifecycle: t1.Sub(t0),
		Layout:    t2.Sub(t1),
	}
}

// SyncPositions copies prepared layout into resolved geometry and runs
// post-layout hooks. Call it after PrepareLayout and before TakeDamage or Draw.
//
// It skips only subtrees whose geometry cannot have changed: in a container
// that stayed in place and lays out its children from the start of its main
// axis, the unchanged children before the first changed one, since a change
// cannot move the children before it. A child is unchanged when nothing in it
// was marked for repainting and, in a container that layout touched, as a
// resize, a child removed or a change to a layout node alone touches it, when
// layout neither touched nor moved the child either. It also does not descend
// into hidden or destroyed renderables, or below a renderable that a clipping
// container hides.
func (r *RootRenderable) SyncPositions(deltaTime time.Duration) FrameStats {
	return r.syncPositions(deltaTime, false)
}

// syncPositions does what SyncPositions does, but skips no unchanged subtree
// when all is set.
func (r *RootRenderable) syncPositions(deltaTime time.Duration, all bool) FrameStats {
	t0 := time.Now()
	nodeCount := 0
	r.syncPositionsWithClip(r.BaseRenderable, deltaTime, 0, 0, nil, all, &nodeCount)
	return FrameStats{Sync: time.Since(t0), NodeCount: nodeCount}
}

// TakeDamage returns the region of the scene that changed since the last frame,
// or an empty rectangle when nothing did. Call it after SyncPositions.
//
// It leaves the scene unchanged, so each change is reported once. The caller
// must draw the whole region, or the changes in it never show.
func (r *RootRenderable) TakeDamage() buffer.Rect {
	var damage buffer.Rect
	r.collectDamage(r.BaseRenderable, nil, &damage)
	return damage
}

// ResetDamage discards the damage of every renderable in the scene. Call it
// when the frame repaints in full, which leaves nothing for the next one to
// restore.
func (r *RootRenderable) ResetDamage() {
	r.TakeDamage()
}

// collectDamage accumulates the damage of node's subtree.
//
// A clipping container bounds the damage of everything inside it, because
// nothing inside can reach a cell the container clips away.
//
// It settles each node it visits, so nothing is left changed for the next
// frame. A node this frame does not show already carries what its descendants
// left behind, so it is not descended into.
func (r *RootRenderable) collectDamage(node render.Renderable, scissor *buffer.Rect, damage *buffer.Rect) {
	nodeDamage := node.Damage()
	if scissor != nil {
		nodeDamage = nodeDamage.Intersect(*scissor)
	}
	*damage = damage.Union(nodeDamage)

	shown := inView(node, scissor)
	node.Settle(shown)
	if !shown {
		return
	}

	childScissor := scissor
	if rect, clips := clipRect(node); clips {
		childScissor = &rect
	}

	stacked := stacksFromStart(node.LayoutNode())
	for _, child := range node.ChildrenRaw() {
		// A clean child of a container that stacks from the start holds no
		// change, and nothing before the first change could have moved.
		if stacked && !changedBelow(child) {
			continue
		}
		stacked = false
		r.collectDamage(child, childScissor, damage)
	}
}

// changedBelow reports whether node or anything under it changed since the last
// frame, which is what traversal must descend for.
func changedBelow(node render.Renderable) bool {
	return node.IsDirty() || node.ChildDirty()
}

// relaid reports whether layout may have moved or resized n, a child of a
// container that layout touched, since the scene last resolved it: whether n
// or a descendant was marked dirty, or layout moved or resized n.
func relaid(n *layout.Node) bool {
	return n.Touched() || n.Relaid()
}

// stacksFromStart reports whether n places its children from the start of the
// main axis, where a change to one child cannot move the children before it.
//
// Centring, end alignment, and space distribution all move earlier children
// when a later one resizes, and wrapping moves them across lines.
func stacksFromStart(n *layout.Node) bool {
	return n.JustifyContent == layout.JustifyStart &&
		n.FlexWrap == layout.WrapNone &&
		!n.FlexDirection.IsReverse()
}

// executeRender synchronizes positions from prepared layout, builds commands,
// and executes them into buf. Call it after PrepareLayout.
//
// It draws the complete scene, so it visits every renderable in view, changed
// or not, and leaves no damage for the next frame.
func (r *RootRenderable) executeRender(buf *buffer.Buffer, deltaTime time.Duration) FrameStats {
	sync := r.syncPositions(deltaTime, true)
	r.ResetDamage()
	stats := r.Draw(buf, deltaTime, buffer.Rect{})
	stats.Sync = sync.Sync
	stats.NodeCount = sync.NodeCount
	return stats
}

// Draw builds and executes render commands for the renderables intersecting
// damage. An empty rectangle draws the complete scene. Call it after
// SyncPositions.
//
// Callers must clear the damaged region first, because renderables paint their
// content over whatever the buffer already holds.
//
// Painting is confined to the damaged region. A renderable that draws outside
// its own rectangle would otherwise write cells the frame never cleared, which
// no longer match what the caller records as painted.
func (r *RootRenderable) Draw(buf *buffer.Buffer, deltaTime time.Duration, damage buffer.Rect) FrameStats {
	var damaged *buffer.Rect
	if !damage.IsEmpty() {
		damaged = &damage
	}

	// Build the ordered command stream for the damaged region.
	t0 := time.Now()
	var commands []drawCommand
	r.collectRenderCommandsWithScissor(r.BaseRenderable, &commands, nil, damaged)
	t1 := time.Now()

	// Visible render commands repopulate the hit grid.
	r.Host().ClearHitGrid()

	// Confine every write to the damage. Nested pushes intersect, so a clipping
	// container still narrows this further.
	if damaged != nil {
		buf.PushScissorRect(damage.X, damage.Y, damage.Width, damage.Height)
	}

	// Execute render and stack operations in order.
	t2 := time.Now()
	for _, cmd := range commands {
		switch cmd.Action {
		case drawRender:
			if cmd.Target != nil && !cmd.Target.IsDestroyed() {
				cmd.Target.Render(buf, deltaTime)
			}
		case drawPushScissor:
			buf.PushScissorRect(cmd.X, cmd.Y, cmd.Width, cmd.Height)
			r.Host().PushHitGridScissorRect(cmd.ScreenX, cmd.ScreenY, cmd.Width, cmd.Height)
		case drawPopScissor:
			buf.PopScissorRect()
			r.Host().PopHitGridScissorRect()
		}
	}
	t3 := time.Now()

	if damaged != nil {
		buf.PopScissorRect()
	}

	// Sync and NodeCount belong to SyncPositions, which Draw does not run.
	return FrameStats{
		Commands: t1.Sub(t0),
		Render:   t3.Sub(t2),
		CmdCount: len(commands),
	}
}

// syncPositionsWithClip resolves the geometry of node and every descendant it
// reached, and runs post-layout hooks in pre-order. It does not descend into a
// hidden or destroyed subtree, which paints nothing, nor, unless all is set,
// into an unchanged one.
//
// Each node receives inherited translation without its own translation. After
// OnPostLayout, the node's current translation is added for descendants.
//
// A subtree the clip culls is not descended into either. Every pass culls on
// the same cullRect, so the command pass discards that subtree too.
func (r *RootRenderable) syncPositionsWithClip(node render.Renderable, deltaTime time.Duration, parentTX, parentTY int, clip *buffer.Rect, all bool, nodeCount *int) {
	if node.IsDestroyed() || !node.Visible() {
		// Showing it again marks it for repainting, which resolves it anew.
		node.LayoutNode().MarkSynced()
		return
	}

	*nodeCount++

	// Copy computed geometry and trigger resize handling when dimensions changed.
	prev := node.Rect()
	node.UpdateFromLayoutWithOffset(parentTX, parentTY)

	// A node that moved or resized carries every descendant with it, so none of
	// them can keep the geometry of the previous frame.
	moved := node.Rect() != prev

	// Only a container that layout touched can hold a child that layout moved
	// without marking it: a resize, a child removed or a change to a layout node
	// alone touches every ancestor of what it changed, but marks nothing for
	// repainting. The node is resolved now. One outside the clip leaves its
	// subtree as it is; it comes back into view only by moving, or as the clip
	// grows, which moves the clip's container, and either resolves the whole
	// subtree.
	touched := node.LayoutNode().Touched()
	node.LayoutNode().MarkSynced()

	// Do not run post-layout hooks or descend when the node is outside the clip.
	if excludes(clip, node.Rect()) {
		return
	}

	// Post-layout hooks can update descendant translation.
	node.OnPostLayout(deltaTime)

	// Descendants inherit current translation and sticky movement.
	childTX := parentTX + node.TranslateX() + node.StickyOffsetX()
	childTY := parentTY + node.TranslateY() + node.StickyOffsetY()

	// A clipping container supplies the child culling rectangle. One that moved
	// or resized may bring any descendant into view, changed or not.
	childClip := clip
	if rect, clips := clipRect(node); clips {
		childClip = &rect
		all = all || moved
	}

	stacked := !all && !moved && stacksFromStart(node.LayoutNode())
	for _, child := range node.ChildrenRaw() {
		// A clean child of a container that stayed put holds the geometry of
		// the previous frame, and so does its subtree, unless layout touched
		// the container and so may have moved the child unmarked.
		if stacked && !changedBelow(child) && !(touched && relaid(child.LayoutNode())) {
			continue
		}
		stacked = false
		r.syncPositionsWithClip(child, deltaTime, childTX, childTY, childClip, all, nodeCount)
	}
}

// CalculateLayout computes flexbox geometry for the current root dimensions.
func (r *RootRenderable) CalculateLayout() {
	r.LayoutNode().ComputeLayout(r.Width(), r.Height())
}

// updateLayout synchronizes positions, runs post-layout hooks with zero delta,
// and returns render commands without executing them.
func (r *RootRenderable) updateLayout() []drawCommand {
	r.syncPositions(0, true)
	var commands []drawCommand
	r.collectRenderCommands(r.BaseRenderable, &commands)
	return commands
}

// scissorRect contains a clipping region used for subtree culling.
// clipRect returns the rectangle node bounds its descendants to, and reports
// whether node bounds them at all. Every pass uses this one, so they agree on
// what a container hides.
//
// It is the container's whole box, not the box its scissor command carries,
// which padding insets further. Culling on the wider rectangle only keeps
// renderables the buffer then clips away.
func clipRect(node render.Renderable) (buffer.Rect, bool) {
	switch node.LayoutNode().Overflow {
	case layout.OverflowScroll, layout.OverflowHidden:
		return node.Rect(), true
	}
	return buffer.Rect{}, false
}

// inView reports whether a frame shows any of node, given the clip of the
// containers around it, which may be nil. It shows nothing of the subtree of a
// node that is not in view.
func inView(node render.Renderable, clip *buffer.Rect) bool {
	return !node.IsDestroyed() && node.Visible() && !excludes(clip, node.Rect())
}

// excludes reports whether rect lies entirely outside clip. A nil clip excludes
// nothing.
func excludes(clip *buffer.Rect, rect buffer.Rect) bool {
	if clip == nil {
		return false
	}
	return rect.Right() <= clip.X || rect.X >= clip.Right() ||
		rect.Bottom() <= clip.Y || rect.Y >= clip.Bottom()
}

// collectRenderCommands builds a depth-first command stream from synchronized
// widget positions. Nodes outside an active clipping region are omitted with
// their subtrees.
func (r *RootRenderable) collectRenderCommands(node render.Renderable, commands *[]drawCommand) {
	r.collectRenderCommandsWithScissor(node, commands, nil, nil)
}

// collectRenderCommandsWithScissor appends the command stream for node's
// subtree. Either region may be nil.
//
// scissor comes from a clipping container and applies to descendants, so a
// subtree outside it cannot paint and is culled whole.
//
// damage is fixed for the frame. A subtree paints inside its root, so a node
// outside the damage encloses nothing inside it and is culled whole too.
func (r *RootRenderable) collectRenderCommandsWithScissor(node render.Renderable, commands *[]drawCommand, scissor, damage *buffer.Rect) {
	if !inView(node, scissor) {
		return
	}

	// A subtree whose root misses the damage holds nothing inside it, because a
	// subtree paints inside its root.
	if excludes(damage, node.Rect()) {
		return
	}

	cull, needsScissor := clipRect(node)

	// Render the container before clipping its descendants so its border remains
	// visible.
	*commands = append(*commands, drawCommand{
		Action: drawRender,
		Target: node,
	})

	// Inset descendant clipping by resolved padding.
	sx, sy := node.X(), node.Y()
	sw, sh := node.Width(), node.Height()
	if needsScissor {

		ln := node.LayoutNode()
		if pt, ok := ln.PaddingTop.Resolve(sh); ok && pt > 0 {
			sy += pt
			sh -= pt
		}
		if pb, ok := ln.PaddingBottom.Resolve(sh); ok && pb > 0 {
			sh -= pb
		}
		if pl, ok := ln.PaddingLeft.Resolve(sw); ok && pl > 0 {
			sx += pl
			sw -= pl
		}
		if pr, ok := ln.PaddingRight.Resolve(sw); ok && pr > 0 {
			sw -= pr
		}
		if sw < 0 {
			sw = 0
		}
		if sh < 0 {
			sh = 0
		}

		*commands = append(*commands, drawCommand{
			Action:  drawPushScissor,
			X:       sx,
			Y:       sy,
			Width:   sw,
			Height:  sh,
			ScreenX: sx,
			ScreenY: sy,
		})
	}

	// Cull descendants on the container's whole box, which is what layout
	// traversal culls on too. The emitted scissor still clips painting to the
	// narrower inset box.
	childScissor := scissor
	if needsScissor {
		childScissor = &cull
	}

	r.collectChildCommands(node, commands, childScissor, damage)

	if needsScissor {
		*commands = append(*commands, drawCommand{
			Action: drawPopScissor,
		})
	}
}

// collectChildCommands appends child command streams. In a scroll container,
// sticky children follow non-sticky siblings so they paint on top.
func (r *RootRenderable) collectChildCommands(node render.Renderable, commands *[]drawCommand, scissor, damage *buffer.Rect) {
	children := node.ChildrenRaw()
	if node.LayoutNode().Overflow != layout.OverflowScroll {
		for _, child := range children {
			r.collectRenderCommandsWithScissor(child, commands, scissor, damage)
		}
		return
	}
	// Paint non-sticky children before sticky children.
	for _, child := range children {
		if child.LayoutNode().Sticky != layout.StickyNone {
			continue
		}
		r.collectRenderCommandsWithScissor(child, commands, scissor, damage)
	}
	for _, child := range children {
		if child.LayoutNode().Sticky == layout.StickyNone {
			continue
		}
		r.collectRenderCommandsWithScissor(child, commands, scissor, damage)
	}
}

// Resize updates the root viewport dimensions and requests a new frame.
func (r *RootRenderable) Resize(width, height int) {
	r.SetBounds(0, 0, width, height)
	r.LayoutNode().Width = layout.Points(width)
	r.LayoutNode().Height = layout.Points(height)
	r.LayoutNode().MarkDirty()
	r.RequestRender()
}
