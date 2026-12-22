package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// A camera's page shows its current picture, only for a camera that is there, online and not hidden.
func TestCameraPageShowsItsPicture(t *testing.T) {
	var frame bytes.Buffer
	if err := jpeg.Encode(&frame, image.NewRGBA(image.Rect(0, 0, 64, 36)), nil); err != nil {
		t.Fatal(err)
	}
	f := newFakeHA(t)
	asked := 0
	f.more = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/api/camera_proxy/") {
			return false
		}
		asked++
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(frame.Bytes())
		return true
	}
	f.state["camera.porch"] = State{EntityID: "camera.porch", State: "idle", Attributes: map[string]any{"friendly_name": "Porch"}}
	f.state["camera.off"] = State{EntityID: "camera.off", State: "unavailable", Attributes: map[string]any{"friendly_name": "Off"}}
	f.state["camera.away"] = State{EntityID: "camera.away", State: "idle", Attributes: map[string]any{"friendly_name": "Away"}}
	f.areas = `[["living","Living",["camera.porch","camera.off"]],["away","Away",["camera.away"]]]`
	a := newTestApp(t, f, Config{HiddenAreas: []string{"Away"}})

	page := func(e string, version int) *wire.Component {
		t.Helper()
		v, err := a.render(context.Background(), reqV(version, pageState{Entity: e}, "", nil))
		if err != nil {
			t.Fatal(err)
		}
		for _, sec := range v.Sections {
			for _, c := range sec.Items {
				if c.Type == wire.ComponentImage {
					return &c
				}
			}
		}
		return nil
	}
	c := page("camera.porch", 6)
	if c == nil || c.Src == nil || !strings.HasSuffix(c.Src.Ref, ":camera.porch") {
		t.Fatalf("camera page's picture = %+v", c)
	}
	if page("camera.off", 6) != nil || page("light.living", 6) != nil || page("camera.porch", 5) != nil {
		t.Error("a picture for an offline camera, a light or an app without images")
	}
	read := func(ref string) (*wire.UIImage, error) {
		return a.image(context.Background(), &ext.ImageRequest{UIImageParams: wire.UIImageParams{Contribution: pageUI, Ref: ref}})
	}
	img, err := read(c.Src.Ref)
	if err != nil || img.Data != base64.StdEncoding.EncodeToString(frame.Bytes()) {
		t.Fatalf("picture = %+v, %v", img, err)
	}
	asked = 0
	for _, e := range []string{"camera.away", "camera.off", "camera.none", "light.living", "camera.porch/../../states", ""} {
		if _, err := read(fmt.Sprintf("%s1:%s", cameraRefPrefix, e)); err == nil {
			t.Errorf("%q answered a picture", e)
		}
	}
	if asked != 0 {
		t.Errorf("asked Home Assistant for %d pictures it should not have", asked)
	}
}
