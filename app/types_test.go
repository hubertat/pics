package app

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/hubertat/pics"
)

// The examples of plan 2.4 must survive decoding and encoding unchanged.
func TestWireExamples(t *testing.T) {
	for _, tt := range []struct {
		into any
		wire string
	}{
		{new(Inventory), `{"files":[{"path":"c/d/DSC_0123.JPG","size":8123456,"sha256":"ab"},
			{"path":"c/d/DSC_0124.JPG","size":8000000},
			{"path":"c/d/DSC_0125.JPG","sha256":"ab","missing":true}],
			"days":[{"path":"c/d","captures":{"DSC_0125-b":["DSC_0125.DNG"]}}],
			"problems":[{"path":"c/e/SHA256SUMS","text":"line 3: malformed"}]}`},
		{new(pics.DaySpec), `{"collection":"2025-01-kampinos","collection_title":"Kampinos","name":"14950121",
			"date":"2025-01-21","title":"","description":"Afternoon walk"}`},
		{new(PutResult), `{"result":"stored"}`},
		{new(PutResult), `{"result":"present","warning":"w"}`},
		{new(pics.Check), `{"path":"c/d/DSC_0123.JPG","status":"ok"}`},
		{new(pics.Check), `{"path":"c/d","status":"unreadable","text":"t"}`},
	} {
		if err := json.Unmarshal([]byte(tt.wire), tt.into); err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(tt.into)
		if err != nil {
			t.Fatal(err)
		}
		var want, got any
		if err := json.Unmarshal([]byte(tt.wire), &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %s\nwant %s", out, tt.wire)
		}
	}
}
