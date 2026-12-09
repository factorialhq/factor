package ui

import (
	"fmt"
	"slices"

	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

type LayeredGraphEdge struct {
	Parent, Child int
	// shown by the arrow, say a quantity
	Label string
}

type LayeredGraphProps struct {
	// one card per node, the graph places them
	Cards []Node
	Edges []LayeredGraphEdge
	// the card size, every card is the same
	CardWidth, CardHeight int
	AriaLabel             string
}

/*
LayeredGraph draws a DAG top down with each node once, including nodes with several parents. Ranks are longest
paths from the roots, independent of the input order, and each layer is ordered by where its parents sit so edges
cross less. An edge skipping layers runs between the cards of the layers it crosses. The edges must not form a cycle.
*/
func LayeredGraph(props LayeredGraphProps) Node {
	layout := LayoutLayeredGraph(len(props.Cards), props.Edges, props.CardWidth, props.CardHeight, LayeredGraphDown)
	paths, labels := []Node{}, []Node{}
	for i, edge := range props.Edges {
		el := layout.Edges[i]
		paths = append(paths, El("path", Attr("d", el.Path), Attr("fill", "none"), Attr("stroke", "currentColor"), Attr("stroke-width", "1.5")),
			El("path", Attr("d", el.Arrow), Attr("fill", "currentColor")))
		if edge.Label != "" {
			labels = append(labels, Span(
				Class("absolute -translate-x-1/2 -translate-y-1/2 border border-border bg-bg px-1 font-mono text-[10px] leading-4 text-muted"),
				Style(fmt.Sprintf("left:%dpx;top:%dpx", el.LabelX, el.LabelY)), Text(edge.Label)))
		}
	}
	cards := make([]Node, 0, len(props.Cards))
	for _, i := range layout.Order {
		cards = append(cards, Div(Class("absolute"), Style(fmt.Sprintf("left:%dpx;top:%dpx;width:%dpx;height:%dpx", layout.X[i], layout.Y[i], props.CardWidth, props.CardHeight)),
			props.Cards[i],
			Span(Class("sr-only"), Text(fmt.Sprintf("%d parents, %d children.", len(layout.Parents[i]), len(layout.Children[i])))),
		))
	}
	return Div(Class("max-h-[75svh] overflow-auto p-1"), TabIndex("0"), Role("region"), Attr("aria-label", props.AriaLabel),
		Div(Class("relative mx-auto"), Style(fmt.Sprintf("width:%dpx;height:%dpx", layout.Width, layout.Height)),
			El("svg", Attr("xmlns", "http://www.w3.org/2000/svg"), Attr("width", fmt.Sprint(layout.Width)), Attr("height", fmt.Sprint(layout.Height)), Class("pointer-events-none absolute inset-0 text-muted"), Attr("aria-hidden", "true"), Group(paths)),
			Group(cards), Group(labels)))
}

// LayeredGraphLayout places a LayeredGraph's cards and edges without drawing them, for a caller that draws its own.
type LayeredGraphLayout struct {
	// each card's top left corner, by input index
	X, Y []int
	// input indexes layer by layer, roots first
	Order             []int
	Parents, Children [][]int
	// the canvas
	Width, Height int
	// by input edge
	Edges []LayeredGraphEdgeLayout
	// by layer, roots first: where its cards start along the way the graph reads (the top of its row going up or
	// down, the left of its column going left or right)
	LayerAt []int
	// by layer, roots first: its cards' input indexes, in the order they're drawn across it. The order doesn't depend
	// on the direction, so either layout's says what a layer holds.
	Layers [][]int
}

// LayeredGraphDirection is the way a layered graph reads, from its roots to what they lead to
type LayeredGraphDirection int

const (
	LayeredGraphDown LayeredGraphDirection = iota
	LayeredGraphUp
	LayeredGraphRight
)

type LayeredGraphEdgeLayout struct {
	// Path is an SVG path from the parent to the child; Arrow is a filled head where it meets the child
	Path, Arrow    string
	LabelX, LabelY int
}

/*
LayoutLayeredGraph is LayeredGraph's layout, reading in dir. Up mirrors Down, so the roots sit at the bottom and the
edges point up: the way a roadmap reads, from what can start now up to what everything builds toward. Right turns it on
its side, layers becoming columns.

The layout works in two axes, across a layer and along the way it reads, and turns them into x and y last.
*/
func LayoutLayeredGraph(count int, edges []LayeredGraphEdge, cardWidth, cardHeight int, dir LayeredGraphDirection) LayeredGraphLayout {
	const cardGap, waypointGap, rowGap, padding, sweeps = 24, 14, 64, 8, 8
	horizontal := dir == LayeredGraphRight
	mirrored := dir == LayeredGraphUp
	// a card's size across its layer, and along the way the graph reads
	across, along := cardWidth, cardHeight
	if horizontal {
		across, along = cardHeight, cardWidth
	}
	parents, children := make([][]int, count), make([][]int, count)
	for _, edge := range edges {
		if edge.Parent < 0 || edge.Parent >= count || edge.Child < 0 || edge.Child >= count {
			panic("Layered graph edge has a missing node")
		}
		parents[edge.Child] = append(parents[edge.Child], edge.Parent)
		children[edge.Parent] = append(children[edge.Parent], edge.Child)
	}
	ranks, pending := make([]int, count), make([]int, count)
	queue := []int{}
	for i := range count {
		pending[i] = len(parents[i])
		if pending[i] == 0 {
			queue = append(queue, i)
		}
	}
	maxRank := 0
	for head := 0; head < len(queue); head++ {
		p := queue[head]
		for _, c := range children[p] {
			ranks[c] = max(ranks[c], ranks[p]+1)
			maxRank = max(maxRank, ranks[c])
			pending[c]--
			if pending[c] == 0 {
				queue = append(queue, c)
			}
		}
	}
	if len(queue) != count {
		panic("Layered graph contains a cycle")
	}

	// An edge skipping layers gets a waypoint in each layer it crosses. Waypoints are ordered and placed with the
	// cards, so a long edge runs through its own gap between them rather than around the whole graph.
	// Nodes past count are waypoints; up and down are each node's neighbours one layer away.
	rank := slices.Clone(ranks)
	up, down := make([][]int, count), make([][]int, count)
	chains := make([][]int, len(edges))
	for e, edge := range edges {
		prev := edge.Parent
		for r := ranks[edge.Parent] + 1; r < ranks[edge.Child]; r++ {
			w := len(rank)
			rank = append(rank, r)
			up, down = append(up, nil), append(down, nil)
			chains[e] = append(chains[e], w)
			down[prev], up[w] = append(down[prev], w), append(up[w], prev)
			prev = w
		}
		down[prev], up[edge.Child] = append(down[prev], edge.Child), append(up[edge.Child], prev)
	}
	nodes := len(rank)
	isCard := func(n int) bool { return n < count }

	layers := make([][]int, maxRank+1)
	for _, i := range queue {
		layers[ranks[i]] = append(layers[ranks[i]], i)
	}
	for n := count; n < nodes; n++ {
		layers[rank[n]] = append(layers[rank[n]], n)
	}

	// order: barycenter sweeps down and up, keeping the order with the fewest crossings
	pos := make([]float64, nodes)
	place := func() {
		for _, layer := range layers {
			for col, n := range layer {
				pos[n] = float64(col)
			}
		}
	}
	crossings := func() int {
		total := 0
		for r := 0; r < maxRank; r++ {
			type pair struct{ a, b float64 }
			var pairs []pair
			for _, n := range layers[r] {
				for _, m := range down[n] {
					pairs = append(pairs, pair{pos[n], pos[m]})
				}
			}
			for i := range pairs {
				for j := i + 1; j < len(pairs); j++ {
					if (pairs[i].a-pairs[j].a)*(pairs[i].b-pairs[j].b) < 0 {
						total++
					}
				}
			}
		}
		return total
	}
	sortLayer := func(layer []int, neighbours [][]int) {
		key := make(map[int]float64, len(layer))
		for _, n := range layer {
			key[n] = pos[n]
			if len(neighbours[n]) > 0 {
				sum := 0.0
				for _, m := range neighbours[n] {
					sum += pos[m]
				}
				key[n] = sum / float64(len(neighbours[n]))
			}
		}
		slices.SortStableFunc(layer, func(a, b int) int {
			switch {
			case key[a] < key[b]:
				return -1
			case key[a] > key[b]:
				return 1
			}
			return 0
		})
		for col, n := range layer {
			pos[n] = float64(col)
		}
	}
	place()
	best, bestCrossings := cloneLayers(layers), crossings()
	for sweep := 0; sweep < sweeps && bestCrossings > 0; sweep++ {
		if sweep%2 == 0 {
			for r := 1; r <= maxRank; r++ {
				sortLayer(layers[r], up)
			}
		} else {
			for r := maxRank - 1; r >= 0; r-- {
				sortLayer(layers[r], down)
			}
		}
		if c := crossings(); c < bestCrossings {
			best, bestCrossings = cloneLayers(layers), c
		}
	}
	layers = best

	// x, across the layers: each node's centre, pulled toward its neighbours' while keeping the order and the gaps
	width := func(n int) float64 {
		if isCard(n) {
			return float64(across)
		}
		return 0
	}
	gap := func(a, b int) float64 {
		g := float64(waypointGap)
		if isCard(a) && isCard(b) {
			g = cardGap
		}
		return (width(a)+width(b))/2 + g
	}
	x := make([]float64, nodes)
	widest := 0.0
	for _, layer := range layers {
		w := 0.0
		for i, n := range layer {
			if i > 0 {
				w += gap(layer[i-1], n)
			}
		}
		widest = max(widest, w)
	}
	for _, layer := range layers {
		w := 0.0
		for i, n := range layer {
			if i > 0 {
				w += gap(layer[i-1], n)
			}
		}
		at := (widest - w) / 2
		for i, n := range layer {
			if i > 0 {
				at += gap(layer[i-1], n)
			}
			x[n] = at
		}
	}
	align := func(layer []int, neighbours [][]int) {
		want := make([]float64, len(layer))
		for i, n := range layer {
			want[i] = x[n]
			if len(neighbours[n]) > 0 {
				sum := 0.0
				for _, m := range neighbours[n] {
					sum += x[m]
				}
				want[i] = sum / float64(len(neighbours[n]))
			}
		}
		// packed from the left and from the right, then averaged: both keep every gap, so their mean does too
		left, right := make([]float64, len(layer)), make([]float64, len(layer))
		for i := range layer {
			left[i] = want[i]
			if i > 0 {
				left[i] = max(want[i], left[i-1]+gap(layer[i-1], layer[i]))
			}
		}
		for i := len(layer) - 1; i >= 0; i-- {
			right[i] = want[i]
			if i < len(layer)-1 {
				right[i] = min(want[i], right[i+1]-gap(layer[i], layer[i+1]))
			}
		}
		for i, n := range layer {
			x[n] = (left[i] + right[i]) / 2
		}
	}
	for pass := 0; pass < 4; pass++ {
		for r := 1; r <= maxRank; r++ {
			align(layers[r], up)
		}
		for r := maxRank - 1; r >= 0; r-- {
			align(layers[r], down)
		}
	}
	lo, hi := 0.0, 0.0
	for n := range nodes {
		if n == 0 || x[n]-width(n)/2 < lo {
			lo = x[n] - width(n)/2
		}
		if n == 0 || x[n]+width(n)/2 > hi {
			hi = x[n] + width(n)/2
		}
	}
	cx := make([]int, nodes)
	for n := range nodes {
		cx[n] = int(x[n]-lo+0.5) + padding
	}
	canvasWidth := int(hi-lo+0.5) + padding*2
	if nodes == 0 {
		canvasWidth = padding * 2
	}
	// y, along the way the graph reads, top down: turn places it last
	height := padding*2 + len(layers)*along + (len(layers)-1)*rowGap
	top := func(r int) int { return padding + r*(along+rowGap) }

	// ports: a card's edges leave and arrive spread along its edge, in the order of where they go, so they don't
	// all meet in one point
	outPort, inPort := make([]int, len(edges)), make([]int, len(edges))
	firstHop := func(e int) int {
		if len(chains[e]) > 0 {
			return chains[e][0]
		}
		return edges[e].Child
	}
	lastHop := func(e int) int {
		if len(chains[e]) > 0 {
			return chains[e][len(chains[e])-1]
		}
		return edges[e].Parent
	}
	spread := func(node int, edgeIDs []int, toward func(int) int, ports []int) {
		slices.SortStableFunc(edgeIDs, func(a, b int) int { return cx[toward(a)] - cx[toward(b)] })
		step := 0
		if len(edgeIDs) > 1 {
			step = min(18, across/2/(len(edgeIDs)-1))
		}
		for i, e := range edgeIDs {
			ports[e] = cx[node] + (2*i-len(edgeIDs)+1)*step/2
		}
	}
	outgoing, incoming := make([][]int, count), make([][]int, count)
	for e, edge := range edges {
		outgoing[edge.Parent] = append(outgoing[edge.Parent], e)
		incoming[edge.Child] = append(incoming[edge.Child], e)
	}
	for n := range count {
		spread(n, outgoing[n], firstHop, outPort)
		spread(n, incoming[n], lastHop, inPort)
	}

	// everything is placed top down, then turn mirrors each y when the graph reads bottom up and swaps x and y when
	// it reads sideways
	turn := func(x, y int) (int, int) {
		if mirrored {
			y = height - y
		}
		if horizontal {
			return y, x
		}
		return x, y
	}
	point := func(x, y int) string {
		tx, ty := turn(x, y)
		return fmt.Sprintf("%d %d", tx, ty)
	}
	curve := func(x1, y1, x2, y2 int) string {
		mid := (y1 + y2) / 2
		return " C " + point(x1, mid) + " " + point(x2, mid) + " " + point(x2, y2)
	}
	edgeLayouts := make([]LayeredGraphEdgeLayout, 0, len(edges))
	for e, edge := range edges {
		p, c := edge.Parent, edge.Child
		x1, y1 := outPort[e], top(ranks[p])+along
		x2, y2 := inPort[e], top(ranks[c])
		d := "M " + point(x1, y1)
		px, py := x1, y1
		for _, w := range chains[e] {
			// through the waypoint's layer as a straight line, where the cards beside it are
			d += curve(px, py, cx[w], top(rank[w]))
			px, py = cx[w], top(rank[w])+along
			// straight along the way the graph reads
			if tx, ty := turn(px, py); horizontal {
				d += fmt.Sprintf(" H %d", tx)
			} else {
				d += fmt.Sprintf(" V %d", ty)
			}
		}
		d += curve(px, py, x2, y2)
		arrow := "M " + point(x2, y2) + " L " + point(x2-4, y2-6) + " L " + point(x2+4, y2-6) + " Z"
		lx, ly := turn((px+x2)/2, (py+y2)/2)
		edgeLayouts = append(edgeLayouts, LayeredGraphEdgeLayout{Path: d, Arrow: arrow, LabelX: lx, LabelY: ly})
	}

	// where a layer's cards start along the way the graph reads
	layerAt := func(r int) int {
		if mirrored {
			return height - top(r) - along
		}
		return top(r)
	}
	xs, ys := make([]int, count), make([]int, count)
	for n := range count {
		xs[n], ys[n] = cx[n]-across/2, layerAt(ranks[n])
		if horizontal {
			xs[n], ys[n] = ys[n], xs[n]
		}
	}
	layerStarts := make([]int, len(layers))
	for r := range layers {
		layerStarts[r] = layerAt(r)
	}
	layerCards := make([][]int, len(layers))
	for r, layer := range layers {
		for _, n := range layer {
			if isCard(n) {
				layerCards[r] = append(layerCards[r], n)
			}
		}
	}
	outWidth, outHeight := canvasWidth, height
	if horizontal {
		outWidth, outHeight = height, canvasWidth
	}
	return LayeredGraphLayout{
		X: xs, Y: ys, Order: queue, Parents: parents, Children: children,
		Width: outWidth, Height: outHeight, Edges: edgeLayouts,
		LayerAt: layerStarts, Layers: layerCards,
	}
}

func cloneLayers(layers [][]int) [][]int {
	out := make([][]int, len(layers))
	for i, layer := range layers {
		out[i] = slices.Clone(layer)
	}
	return out
}
