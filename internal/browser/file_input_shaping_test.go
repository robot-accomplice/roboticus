package browser

import (
	"strings"
	"testing"
)

func TestShapeReadPage_TagsFileInputWithUploadToolHint(t *testing.T) {
	payload := []byte(`{
		"result": {
			"value": {
				"url": "https://example.com/apply",
				"title": "Application Form",
				"elements": [
					{"ref": "edf1", "tag": "input", "type": "file", "name": "Resume"},
					{"ref": "e0do", "tag": "input", "type": "text", "name": "Full Name"}
				]
			}
		}
	}`)

	shaped, ok := ShapeReadPageForModel(payload, 4000)
	if !ok {
		t.Fatal("expected ShapeReadPageForModel to succeed")
	}
	if !strings.Contains(shaped, `edf1 input/file "Resume" [use browser_set_file_input]`) {
		t.Fatalf("expected file input line to guide model to browser_set_file_input, got:\n%s", shaped)
	}
	if strings.Contains(shaped, `"Full Name" [use browser_set_file_input]`) {
		t.Fatalf("text input must not carry file-upload hint:\n%s", shaped)
	}
}

func TestCdpTypeScript_FileInputRefusalNamesSetFileInputTool(t *testing.T) {
	js := cdpTypeScript(&BrowserAction{Ref: "edf1", Text: "/tmp/resume.pdf"})
	if !strings.Contains(js, "Use browser_set_file_input with this ref") {
		t.Fatalf("expected cdpTypeScript file-input error to steer directly to browser_set_file_input:\n%s", js)
	}
}
