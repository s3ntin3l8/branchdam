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

## Multilingual model

`clip_text_xlm_roberta.json` and `clip_image_xlm_roberta.json` were recorded
from the same image (`MACHINE_LEARNING_MODEL_REVISION=v2`) with model
`XLM-Roberta-Large-Vit-B-16Plus`, the multilingual model the settings
recommend:

- text: `entries={"clip":{"textual":{"modelName":"XLM-Roberta-Large-Vit-B-16Plus"}}}`,
  `text=Sonnenuntergang am Strand`
- image: `entries={"clip":{"visual":{"modelName":"XLM-Roberta-Large-Vit-B-16Plus"}}}`
  and the same 640x360 `testsrc` JPEG

Same request shape and response structure as above (`clip`, plus
`imageHeight`/`imageWidth` for the image), but **640** dimensions. The
recorded vectors were unit length (norm 1.0000001 and 0.9999999). No
`language` option is needed: the text encoder is XLM-RoBERTa, which reads
German and English (and many other languages) directly. The German query and
`sunset at the beach` came back with cosine similarity 0.9994.

The values are synthetic the same way (seeds 755 and 756, 640 values). The
first request for the model downloads it (about 5.7 GB in the model cache;
86 s here); `ViT-B-32__openai` is about 1.5 GB. A model name the service does
not know is answered with the same 422 as a misspelt key.

To re-record after changing the pinned tag: run the image, POST the requests
above, and replace the vector values the same way.
