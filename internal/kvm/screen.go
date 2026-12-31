package kvm

import "math"

// ScreenBounds describes the virtual desktop rectangle in desktop pixel coordinates.
type ScreenBounds struct {
	Left   int `json:"left"`
	Top    int `json:"top"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Valid reports whether the bounds have positive dimensions.
func (b ScreenBounds) Valid() bool {
	return b.Width > 0 && b.Height > 0
}

// Right returns the inclusive rightmost pixel coordinate.
func (b ScreenBounds) Right() int {
	if b.Width <= 0 {
		return b.Left
	}
	return b.Left + b.Width - 1
}

// Bottom returns the inclusive bottommost pixel coordinate.
func (b ScreenBounds) Bottom() int {
	if b.Height <= 0 {
		return b.Top
	}
	return b.Top + b.Height - 1
}

// Center returns the midpoint pixel coordinate of the desktop rectangle.
func (b ScreenBounds) Center() (int, int) {
	if !b.Valid() {
		return 0, 0
	}
	return b.Left + b.Width/2, b.Top + b.Height/2
}

// ClampPoint clamps (x, y) to lie within the inclusive desktop rectangle.
func (b ScreenBounds) ClampPoint(x, y int) (int, int) {
	if !b.Valid() {
		return x, y
	}
	if x < b.Left {
		x = b.Left
	} else if x > b.Right() {
		x = b.Right()
	}
	if y < b.Top {
		y = b.Top
	} else if y > b.Bottom() {
		y = b.Bottom()
	}
	return x, y
}

// EdgeRatio returns the normalized [0, 1] coordinate along the given edge.
// Left/Right edges use the vertical position; Top/Bottom edges use horizontal.
func (b ScreenBounds) EdgeRatio(edge Edge, x, y int) float64 {
	if !b.Valid() {
		return 0.5
	}
	switch edge {
	case EdgeLeft, EdgeRight:
		if b.Height <= 1 {
			return 0.5
		}
		return clamp01(float64(y-b.Top) / float64(b.Height-1))
	case EdgeTop, EdgeBottom:
		if b.Width <= 1 {
			return 0.5
		}
		return clamp01(float64(x-b.Left) / float64(b.Width-1))
	default:
		return 0.5
	}
}

// PointForEdgeEntry computes the pixel coordinate inset by inset pixels from
// the specified entry edge at the given normalized ratio in [0, 1].
func (b ScreenBounds) PointForEdgeEntry(edge Edge, ratio float64, inset int) (int, int) {
	if !b.Valid() {
		return 0, 0
	}
	r := clamp01(ratio)
	if inset < 0 {
		inset = 0
	}
	maxInsetX := b.Width / 4
	maxInsetY := b.Height / 4
	ix := inset
	if ix > maxInsetX {
		ix = maxInsetX
	}
	iy := inset
	if iy > maxInsetY {
		iy = maxInsetY
	}

	var x, y int
	switch edge {
	case EdgeLeft:
		x = b.Left + ix
		y = b.Top + int(math.Round(r*float64(max(b.Height-1, 0))))
	case EdgeRight:
		x = b.Right() - ix
		y = b.Top + int(math.Round(r*float64(max(b.Height-1, 0))))
	case EdgeTop:
		x = b.Left + int(math.Round(r*float64(max(b.Width-1, 0))))
		y = b.Top + iy
	case EdgeBottom:
		x = b.Left + int(math.Round(r*float64(max(b.Width-1, 0))))
		y = b.Bottom() - iy
	default:
		x, y = b.Center()
	}
	return b.ClampPoint(x, y)
}

// Normalized converts a desktop pixel coordinate into [0, 1] normalized space.
func (b ScreenBounds) Normalized(x, y int) (float64, float64) {
	if !b.Valid() {
		return 0.5, 0.5
	}
	nx := 0.5
	if b.Width > 1 {
		nx = clamp01(float64(x-b.Left) / float64(b.Width-1))
	}
	ny := 0.5
	if b.Height > 1 {
		ny = clamp01(float64(y-b.Top) / float64(b.Height-1))
	}
	return nx, ny
}
