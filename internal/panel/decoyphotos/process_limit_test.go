//go:build !js

package decoyphotos

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestScaleRefusesAPictureFarPastWhatIsAskedFor(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 4000, 3000))); err != nil {
		t.Fatal(err)
	}
	if _, err := Scale(b.Bytes(), 3, 2, 1880); err == nil {
		t.Error("12 Mpx were decoded")
	}
}
