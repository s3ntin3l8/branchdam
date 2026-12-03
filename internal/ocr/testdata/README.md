# ocr testdata

`ocr_de.json` and `ocr_en.json` are **recorded** from the pinned PaddleOCR
serving container built by `deploy/ocr/Dockerfile`
(`branchdam-ocr:ppocrv5-latin-3.7.0`, PaddleX 3.7.2, PP-OCRv5 server
detector + Latin mobile recogniser). Each frame is a white 1280x720 JPEG
with three black lines of large text; the responses are exactly what
`POST /ocr` returned (plus the trailing newline the repo's end-of-file
hook requires).

To re-record them, start the container and run:

```sh
docker run -d --name branchdam-ocr -p 18080:8080 branchdam-ocr:ppocrv5-latin-3.7.0
curl -s http://127.0.0.1:18080/health

python3 - <<'PY'
import base64, json
body = {
    "file": base64.b64encode(open("frame-de.jpg", "rb").read()).decode("ascii"),
    "fileType": 1,
    "visualize": False,
}
open("request.json", "w").write(json.dumps(body))
PY
curl -s http://127.0.0.1:18080/ocr -H 'Content-Type: application/json' \
  -d @request.json > ocr_de.json
```

`client_test.go` only depends on the documented shape and the recognised
lines; it does not assert on the volatile `logId` or the polygon geometry.
