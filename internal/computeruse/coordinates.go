package computeruse

import (
	"errors"
	"fmt"
)

func (c Command) HasPoint() bool {
	if c.Ref != 0 {
		return false
	}
	switch c.Action {
	case "click", "double_click", "move", "drag":
		return true
	case "scroll":
		return c.DeltaY != nil
	}
	return false
}

func (c Command) validateCoordinates() error {
	switch c.CoordinateSpace {
	case "":
		return nil
	case "pixel", "normalized":
		if !c.HasPoint() {
			return errors.New("coordinate_space requires a pointer action or targeted scroll")
		}
	default:
		return errors.New("coordinate_space must be pixel or normalized")
	}
	if c.CoordinateSpace == "normalized" {
		valid := func(x, y int) bool { return x >= 0 && x <= 1000 && y >= 0 && y <= 1000 }
		if !valid(c.X, c.Y) || (c.Action == "drag" && !valid(c.ToX, c.ToY)) {
			return errors.New("normalized coordinates must be between 0 and 1000")
		}
	}
	return nil
}

// Resolve against the observed PNG, never the OS window bounds. Keep 1000
// inside the image and use the same conversion for both ends of a gesture.
func (c *Command) resolvePoint(width, height int) error {
	if !c.HasPoint() {
		return nil
	}
	if width <= 0 || height <= 0 {
		if c.CoordinateSpace == "normalized" {
			return ErrFrame
		}
		return nil
	}
	if c.CoordinateSpace == "normalized" {
		pixel := func(v, n int) int { return min(n-1, int(int64(v)*int64(n)/1000)) }
		c.X, c.Y = pixel(c.X, width), pixel(c.Y, height)
		if c.Action == "drag" {
			c.ToX, c.ToY = pixel(c.ToX, width), pixel(c.ToY, height)
		}
		c.CoordinateSpace = "pixel"
	}
	if c.X >= width || c.Y >= height || (c.Action == "drag" && (c.ToX >= width || c.ToY >= height)) {
		return fmt.Errorf("point outside %dx%d screenshot; use PNG pixels or coordinate_space=normalized (0..1000)", width, height)
	}
	return nil
}
