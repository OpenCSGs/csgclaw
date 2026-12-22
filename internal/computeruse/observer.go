package computeruse

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"time"
)

// Only a wait predicate uses this crop. It never substitutes for the full
// frame digest, driver capture ID or input revision.
type stabilityObserver struct {
	since    time.Time
	revision uint64
	digest   [32]byte
}

func (o *stabilityObserver) sample(now time.Time, frame Result, region []int) (time.Duration, error) {
	changed := o.revision != frame.FrameRevision
	if changed && len(region) == 4 {
		x, y, w, h := region[0], region[1], region[2], region[3]
		if x < 0 || y < 0 || w <= 0 || h <= 0 || x > frame.Width-w || y > frame.Height-h {
			return 0, errors.New("region outside screenshot; use [x,y,width,height] in image pixels")
		}
		img, err := png.Decode(bytes.NewReader(frame.Data))
		if err != nil {
			return 0, err
		}
		crop := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(crop, crop.Bounds(), img, image.Pt(x, y), draw.Src)
		digest := sha256.Sum256(crop.Pix)
		changed = digest != o.digest
		o.digest = digest
	}
	if o.since.IsZero() || changed {
		o.since = now
	}
	o.revision = frame.FrameRevision
	return now.Sub(o.since), nil
}
