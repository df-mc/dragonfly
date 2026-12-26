package skinutil

import "fmt"

// maxPixels is the most pixels a single skin, cape or animation image may have. It fits a 512x512 skin or 16 stacked
// frames of a 128x128 animation.
const maxPixels = 512 * 512

// ValidateImage returns an error if a client-supplied RGBA image of width by height pixels is too large, or if size is
// not the exact number of bytes that it takes up.
func ValidateImage(width, height, size int) error {
	// Bounding both sides first means that the products below cannot overflow.
	if width < 0 || height < 0 || width > maxPixels || height > maxPixels || uint64(width)*uint64(height) > maxPixels {
		return fmt.Errorf("invalid image dimensions %vx%v", width, height)
	}
	if expected := width * height * 4; size != expected {
		return fmt.Errorf("expected %v bytes for a %vx%v image, got %v", expected, width, height, size)
	}
	return nil
}
