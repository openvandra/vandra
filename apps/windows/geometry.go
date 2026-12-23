package main

type rect struct{ Left, Top, Right, Bottom int32 }

// The window's size on a first launch, at 100% scale.
const (
	firstWidth  = 1280
	firstHeight = 820
	normalDPI   = 96
)

// firstRect is where the window first opens: in the middle of work, the part
// of the monitor no taskbar covers, at the monitor's scale and no larger than
// it. The coordinates are physical pixels.
func firstRect(work rect, dpi uint32) rect {
	if dpi == 0 {
		dpi = normalDPI
	}
	w := min(int32(firstWidth*dpi/normalDPI), work.Right-work.Left)
	h := min(int32(firstHeight*dpi/normalDPI), work.Bottom-work.Top)
	left := work.Left + (work.Right-work.Left-w)/2
	top := work.Top + (work.Bottom-work.Top-h)/2
	return rect{left, top, left + w, top + h}
}

// within is r moved, and cut only where it is larger, to lie inside work.
func within(r, work rect) rect {
	w := min(r.Right-r.Left, work.Right-work.Left)
	h := min(r.Bottom-r.Top, work.Bottom-work.Top)
	left := min(max(r.Left, work.Left), work.Right-w)
	top := min(max(r.Top, work.Top), work.Bottom-h)
	return rect{left, top, left + w, top + h}
}
