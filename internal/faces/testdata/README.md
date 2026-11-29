# predict.json

A `POST /predict` response recorded from
`ghcr.io/immich-app/immich-machine-learning:v3.4.2` (the tag pinned in
`compose.yaml`), model `buffalo_l`, `minScore` 0.7, for a public-domain NASA
portrait scaled to 1600 px. Structure, field names, number formatting,
bounding box, score and image size are as the service returned them.

The `embedding` values are **synthetic** (a seeded random unit vector,
float32, formatted the way orjson formats them), so the repository holds no
real person's face fingerprint. The service returned a vector that was
already unit length (norm 1.0); the client normalises anyway.

To re-record after changing the pinned tag: run the image, POST a frame with
the `entries` shown in `internal/faces/client.go`, and replace the embedding
values the same way.
