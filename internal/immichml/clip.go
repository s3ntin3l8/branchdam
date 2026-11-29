package immichml

import (
	"context"
	"encoding/json"
	"fmt"
)

// CLIP encodes images and text with one CLIP model of the service. Image
// and text vectors share one space, so their dot product scores how well
// a text describes an image.
type CLIP struct {
	*Client
	Model string
}

// NewCLIP returns a CLIP client for model at baseURL.
func NewCLIP(baseURL, model string) *CLIP { return &CLIP{Client: New(baseURL), Model: model} }

type clipResponse struct {
	CLIP string `json:"clip"`
}

// EncodeImage returns the L2-normalised embedding of one JPEG frame.
func (c *CLIP) EncodeImage(ctx context.Context, jpeg []byte) ([]float32, error) {
	if len(jpeg) == 0 {
		return nil, fmt.Errorf("clip: empty image")
	}
	return c.encode(ctx, "visual", Input{Image: jpeg})
}

// EncodeText returns the L2-normalised embedding of a text query.
func (c *CLIP) EncodeText(ctx context.Context, text string) ([]float32, error) {
	return c.encode(ctx, "textual", Input{Text: text})
}

func (c *CLIP) encode(ctx context.Context, kind string, in Input) ([]float32, error) {
	raw, err := c.Predict(ctx, map[string]any{
		"clip": map[string]any{kind: map[string]any{"modelName": c.Model}},
	}, in)
	if err != nil {
		return nil, fmt.Errorf("clip %s: %w", kind, err)
	}
	var r clipResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("clip %s: decode response: %w", kind, err)
	}
	vals, err := ParseEmbedding(r.CLIP, 0)
	if err != nil {
		return nil, fmt.Errorf("clip %s: %w", kind, err)
	}
	// The exported ONNX models already normalise; do it again so a
	// service that does not cannot skew scores.
	return Normalize(vals), nil
}
