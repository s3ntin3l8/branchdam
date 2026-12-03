# ocr testdata

`ocr_de.json` and `ocr_en.json` are **hand-built** from PaddleX's documented
`POST /ocr` response schema, not recorded from a live PaddleOCR container: no
PaddleOCR serving container was started for this package (building and
loading its models was out of scope here). They keep the fields a real answer
carries (`logId`, `errorCode`, `errorMsg`, `result.ocrResults[].prunedResult`
with `model_settings`, `dt_polys`, `text_det_params`, `rec_texts`,
`rec_scores`, `rec_polys`, `rec_boxes`, and `result.dataInfo`), so the parser
is exercised against what `paddlex --serve --pipeline OCR` returns for a
German and an English frame.

If you have such a container, re-record them with:

```sh
python - <<'PY' > request.json
import base64, json
print(json.dumps({
    "file": base64.b64encode(open("frame-de.jpg", "rb").read()).decode("ascii"),
    "fileType": 1,
    "visualize": False,
}))
PY
curl -s http://127.0.0.1:8080/ocr -H 'Content-Type: application/json' \
  -d @request.json > ocr_de.json
```

and keep the recognised lines and scores as recorded. `client_test.go` only
depends on the documented shape, not on the exact words.
