package skinutil

import "fmt"

// maxSide is the highest width and height that the vanilla client accepts for a skin. It is also used for capes and
// animations.
const maxSide = 4096

// ValidateImage returns an error if the dimensions of a client-supplied RGBA image are out of range, or if size is not
// the exact number of bytes that an image of width by height pixels takes up. An image may be empty.
func ValidateImage(width, height, size int) error {
	// Bounding both sides means that the size calculated below cannot overflow.
	if width < 0 || height < 0 || width > maxSide || height > maxSide || (width == 0) != (height == 0) {
		return fmt.Errorf("invalid image dimensions %vx%v", width, height)
	}
	if expected := width * height * 4; size != expected {
		return fmt.Errorf("expected %v bytes for a %vx%v image, got %v", expected, width, height, size)
	}
	return nil
}
