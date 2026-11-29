# CLIP fixtures

`clip_text.json` and `clip_image.json` are `POST /predict` responses
recorded from `ghcr.io/immich-app/immich-machine-learning:v3.4.2` (the tag
pinned in `compose.yaml`) with model `ViT-B-32__openai`:

- text: `entries={"clip":{"textual":{"modelName":"ViT-B-32__openai"}}}`,
  `text=a red car on a bridge`
- image: `entries={"clip":{"visual":{"modelName":"ViT-B-32__openai"}}}` and
  an `image` part holding a 640x360 ffmpeg `testsrc` frame (JPEG)

Structure, field names, key order and image size are as the service
returned them. The service answered a misspelt key inside `clip`
(`"visal"`) with HTTP 422 `{"detail":"Invalid request format."}`.

The `clip` values are **synthetic** (seeded random unit vectors, 512
float32 values, formatted as shortest float32 round-trip decimals like
orjson): the test only needs their shape. The recorded vectors were already
unit length (norm 1.0000004 and 1.0000001); the client normalises anyway.

To re-record after changing the pinned tag: run the image, POST the requests
above, and replace the vector values the same way.
