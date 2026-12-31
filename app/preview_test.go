package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"runtime"
	"testing"
	"time"
)

func TestLimitsDecodes(t *testing.T) {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 80, 60)), nil); err != nil {
		t.Fatal(err)
	}
	files := oneDay()
	files[testDay+"/a.JPG"] = b.String()
	a, _ := newApp(t, files)
	if got, want := cap(previews), min(4, runtime.NumCPU()); got != want {
		t.Fatalf("%d previews at once, want %d", got, want)
	}
	for range cap(previews) {
		previews <- struct{}{}
	}
	defer func() {
		for len(previews) > 0 {
			<-previews
		}
	}()

	preview := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() {
			data, err := a.Preview(ctx, testDay+"/a.JPG", 480)
			if err == nil && !bytes.Equal(data, b.Bytes()) {
				err = errors.New("another photo")
			}
			done <- err
		}()
		select {
		case err := <-done:
			t.Fatalf("Preview did not wait for a free slot: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		return done
	}
	result := func(done <-chan error) error {
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("Preview does not return")
			return nil
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := preview(ctx)
	cancel()
	if err := result(done); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled wait: %v", err)
	}
	done = preview(context.Background())
	<-previews
	if err := result(done); err != nil {
		t.Errorf("after a slot is free: %v", err)
	}
	if got := len(previews); got != cap(previews)-1 {
		t.Errorf("%d slots taken after the preview, want %d", got, cap(previews)-1)
	}
	// With a free slot, the select alone would go on about half of the time.
	for range 100 {
		if _, err := a.Preview(ctx, testDay+"/a.JPG", 480); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled before the call: %v", err)
		}
	}
}
