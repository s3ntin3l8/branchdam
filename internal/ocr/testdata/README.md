# ocr testdata

`ocr_de.json` and `ocr_en.json` are **recorded** from the pinned PaddleOCR
serving container built by `deploy/ocr/Dockerfile`
(`branchdam-ocr:ppocrv5-latin-3.7.0`, built locally before CI published
it; PaddleX 3.7.2, PP-OCRv5 server detector + Latin mobile recogniser). The inputs are the committed
`frame-de.jpg` and `frame-en.jpg`: white 1280x720 JPEGs with three black
lines of large German and English text, rendered once with Pillow (DejaVu
Sans Bold) and committed as the exact frames so re-recording needs no
generator. The responses are exactly what `POST /ocr` returned (plus the
trailing newline the repo's end-of-file hook requires).

To re-record them, start the published container (the engine tag is the
one in `compose.yaml`) from the repository root and run:

```sh
docker run -d --name branchdam-ocr -p 18080:8080 "ghcr.io/s3ntin3l8/branchdam-ocr:$(scripts/ocr-image-tag.sh)"
curl -s http://127.0.0.1:18080/health

cd internal/ocr/testdata
python3 - <<'PY'
import base64, json
for lang in ("de", "en"):
    body = {
        "file": base64.b64encode(open(f"frame-{lang}.jpg", "rb").read()).decode("ascii"),
        "fileType": 1,
        "visualize": False,
    }
    open(f"request-{lang}.json", "w").write(json.dumps(body))
PY
for lang in de en; do
  curl -s http://127.0.0.1:18080/ocr -H 'Content-Type: application/json' \
    -d @request-$lang.json > ocr_$lang.json
done
rm request-de.json request-en.json
```

`client_test.go` only depends on the documented shape and the recognised
lines; it does not assert on the volatile `logId` or the polygon geometry.
