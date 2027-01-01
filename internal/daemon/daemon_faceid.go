package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/camera"
	"roboticus/internal/core"
)

// startFaceRecognitionLoop launches the optional local YuNet + SFace sidecar
// (when provisioned under <InstanceDir>/face-id/) and runs real-time face
// recognition (~2 FPS, ~12ms/frame, $0) on hot LiveStream frames. Recognized
// face boxes, gaze vectors, and identities are published on presence.gaze and
// cached so listen turns immediately know who Duncan is looking at.
func (d *Daemon) startFaceRecognitionLoop(ctx context.Context, cfg core.Config, stream *camera.LiveStream) {
	if d == nil || stream == nil {
		return
	}
	instDir := core.InstanceDir(&cfg)
	sidecar := &camera.FaceIDSidecar{InstanceDir: instDir}
	if _, _, _, ok := sidecar.Provisioned(); !ok {
		log.Debug().Msg("face-ID sidecar not provisioned; using skin/motion gaze tracker")
		return
	}
	store, err := camera.NewFaceprintStore(filepath.Join(instDir, "faceprints.json"))
	if err != nil {
		log.Warn().Err(err).Msg("face-ID: failed to open faceprints store")
		return
	}
	rec := &camera.FaceRecognizer{
		Store:    store,
		Embedder: &camera.HTTPFaceEmbedder{BaseURL: sidecar.BaseURL()},
	}
	d.listenMu.Lock()
	d.faceRecognizer = rec
	d.listenMu.Unlock()

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		if err := sidecar.Run(ctx); err != nil && ctx.Err() == nil {
			log.Warn().Err(err).Msg("face-ID sidecar stopped")
		}
	}()

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		if !sidecar.WaitHealthy(ctx, 10*time.Second) {
			if ctx.Err() == nil {
				log.Warn().Msg("face-ID sidecar did not become healthy within 10s")
			}
			return
		}
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				frame, ok := stream.LatestFrame()
				if !ok || frame == nil || len(frame.Data) == 0 {
					continue
				}
				recCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
				faces, err := rec.Recognize(recCtx, frame.Data)
				cancel()
				if err != nil {
					continue
				}
				var matchedName string
				var primary *camera.RecognizedFace
				for i := range faces {
					if primary == nil {
						primary = &faces[i]
					}
					if faces[i].Matched && matchedName == "" {
						matchedName = faces[i].Name
						primary = &faces[i]
					}
				}
				var arrivalPerson string
				d.listenMu.Lock()
				if matchedName != "" {
					now := time.Now()
					if shouldTriggerPresenceArrival(d.lastSeenPerson, d.lastSeenAt, matchedName, now) {
						arrivalPerson = matchedName
					}
					d.lastSeenPerson = matchedName
					d.lastSeenAt = now
				}
				d.listenMu.Unlock()
				if arrivalPerson != "" {
					d.microReact(context.Background(), "presence_arrival:"+arrivalPerson, "happy", arrivalMicroGreeting(arrivalPerson, time.Now()), arrivalGreetingMinCooldown)
					d.triggerAgencyOnEvent("presence_arrival", arrivalPerson)
				}

				if d.eventBus != nil {
					known := rec.Store.List()
					knownNames := make([]string, 0, len(known))
					for _, fp := range known {
						knownNames = append(knownNames, fp.Name)
					}
					payload := map[string]any{
						"faces":       faces,
						"known_faces": knownNames,
					}
					if primary != nil {
						payload["gaze_x"] = primary.GazeX
						payload["gaze_y"] = primary.GazeY
					}
					if matchedName != "" {
						payload["recognized_person"] = matchedName
						payload["subject"] = matchedName
					}
					d.eventBus.PublishEvent("presence.gaze", payload)
				}
			}
		}
	}()
}

// RememberCurrentFace enrolls the primary face currently visible on the live
// camera stream under name and persists its 128-D SFace faceprint.
func (d *Daemon) RememberCurrentFace(ctx context.Context, name string) (camera.Faceprint, error) {
	return d.RememberCurrentFaceAtBox(ctx, name, nil)
}

// RememberCurrentFaceAtBox enrolls the face closest to targetBox (or largest
// face when targetBox is nil) from the live camera stream.
func (d *Daemon) RememberCurrentFaceAtBox(ctx context.Context, name string, targetBox *[4]float64) (camera.Faceprint, error) {
	if d == nil {
		return camera.Faceprint{}, fmt.Errorf("daemon is nil")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return camera.Faceprint{}, fmt.Errorf("person name is required")
	}
	d.listenMu.Lock()
	rec := d.faceRecognizer
	stream := d.cameraStream
	d.listenMu.Unlock()
	if rec == nil {
		return camera.Faceprint{}, fmt.Errorf("local face-ID sidecar is not active; ensure camera is enabled and face-id models are provisioned")
	}
	if stream == nil {
		return camera.Faceprint{}, fmt.Errorf("camera live stream is not active")
	}
	frame, ok := stream.LatestFrame()
	if !ok || frame == nil || len(frame.Data) == 0 {
		return camera.Faceprint{}, fmt.Errorf("no live camera frame available yet")
	}
	fp, err := rec.EnrollFaceAtBox(ctx, name, frame.Data, targetBox)
	if err != nil {
		return camera.Faceprint{}, err
	}
	d.listenMu.Lock()
	d.lastSeenPerson = fp.Name
	d.lastSeenAt = time.Now()
	d.listenMu.Unlock()
	log.Info().Str("name", fp.Name).Int("samples", fp.SampleCount).Msg("face-ID: enrolled known person faceprint")
	return fp, nil
}

// ListKnownFaces returns all enrolled faceprints.
func (d *Daemon) ListKnownFaces() []camera.Faceprint {
	if d == nil {
		return nil
	}
	d.listenMu.Lock()
	rec := d.faceRecognizer
	d.listenMu.Unlock()
	if rec == nil || rec.Store == nil {
		return nil
	}
	return rec.Store.List()
}

// ForgetKnownFace removes an enrolled faceprint by name.
func (d *Daemon) ForgetKnownFace(name string) (bool, error) {
	if d == nil {
		return false, nil
	}
	name = strings.TrimSpace(name)
	d.listenMu.Lock()
	rec := d.faceRecognizer
	d.listenMu.Unlock()
	if rec == nil || rec.Store == nil {
		return false, fmt.Errorf("faceprint store is unavailable")
	}
	removed, err := rec.Store.Delete(name)
	if err != nil {
		return false, err
	}
	if removed {
		d.listenMu.Lock()
		if strings.EqualFold(d.lastSeenPerson, name) {
			d.lastSeenPerson = ""
			d.lastSeenAt = time.Time{}
		}
		d.listenMu.Unlock()
		log.Info().Str("name", name).Msg("face-ID: forgot known person faceprint")
	}
	return removed, nil
}

// CurrentRecognizedPerson returns the name of a known person seen on camera
// within maxAge, or "" if none.
func (d *Daemon) CurrentRecognizedPerson(maxAge time.Duration) string {
	if d == nil {
		return ""
	}
	d.listenMu.Lock()
	name := d.lastSeenPerson
	seenAt := d.lastSeenAt
	d.listenMu.Unlock()
	if name == "" || time.Since(seenAt) > maxAge {
		return ""
	}
	return name
}
