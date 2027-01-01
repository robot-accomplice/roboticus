package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/camera"
)

// FaceIdentityService is the narrow daemon seam that remember_face drives.
type FaceIdentityService interface {
	RememberCurrentFace(ctx context.Context, name string) (camera.Faceprint, error)
	ListKnownFaces() []camera.Faceprint
	ForgetKnownFace(name string) (bool, error)
}

// RememberFaceTool lets the agent enroll, list, or forget known people's faces
// using the local YuNet + SFace face-ID sidecar ($0, 100% local).
type RememberFaceTool struct {
	svc FaceIdentityService
}

// NewRememberFaceTool creates a remember_face tool backed by svc.
func NewRememberFaceTool(svc FaceIdentityService) *RememberFaceTool {
	return &RememberFaceTool{svc: svc}
}

func (t *RememberFaceTool) Name() string { return "remember_face" }

func (t *RememberFaceTool) Description() string {
	return "Remember, list, or forget a person's face from the live local camera so you recognize who you are looking at (action: remember | list | forget)."
}

func (t *RememberFaceTool) Risk() RiskLevel { return RiskSafe }

func (t *RememberFaceTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"action": {"type": "string", "enum": ["remember", "list", "forget"], "description": "remember enrolls the person currently on camera; list shows known faces; forget removes a saved face."},
			"name": {"type": "string", "description": "Person's name (required for remember and forget, e.g. Jon)."}
		},
		"required": ["action"]
	}`)
}

func (t *RememberFaceTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if t == nil || t.svc == nil {
		return nil, fmt.Errorf("face recognition service is unavailable")
	}
	var in struct {
		Action string `json:"action"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal([]byte(params), &in); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "remember":
		name := strings.TrimSpace(in.Name)
		if name == "" {
			return nil, fmt.Errorf("name is required for action=remember")
		}
		fp, err := t.svc.RememberCurrentFace(ctx, name)
		if err != nil {
			return nil, err
		}
		return &Result{Output: fmt.Sprintf("Remembered %s's face locally (%d sample(s) saved). I will recognize %s on camera.", fp.Name, fp.SampleCount, fp.Name)}, nil
	case "list":
		list := t.svc.ListKnownFaces()
		if len(list) == 0 {
			return &Result{Output: "No faces are enrolled yet."}, nil
		}
		names := make([]string, 0, len(list))
		for _, fp := range list {
			names = append(names, fmt.Sprintf("%s (%d samples)", fp.Name, fp.SampleCount))
		}
		return &Result{Output: "Known faces: " + strings.Join(names, ", ")}, nil
	case "forget":
		name := strings.TrimSpace(in.Name)
		if name == "" {
			return nil, fmt.Errorf("name is required for action=forget")
		}
		ok, err := t.svc.ForgetKnownFace(name)
		if err != nil {
			return nil, err
		}
		if !ok {
			return &Result{Output: fmt.Sprintf("No enrolled face found for %q.", name)}, nil
		}
		return &Result{Output: fmt.Sprintf("Forgot saved faceprint for %s.", name)}, nil
	default:
		return nil, fmt.Errorf("action must be one of: remember, list, forget")
	}
}
