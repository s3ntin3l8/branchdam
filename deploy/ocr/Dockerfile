# Pinned PaddleOCR serving engine for branchDAM's opt-in OCR feature
# (docs/ocr.md). Built and run by compose.yaml's `ocr` profile; there is no
# official image for the plain OCR pipeline, so this builds one from
# PaddleOCR's documented PaddleX serving commands.
#
# The base tag and both Python packages are pinned: branchDAM's client is
# tested against this response shape. Models are not baked in; the first
# start downloads them into /root/.paddlex (mount it as a volume).
FROM python:3.12-slim

# OpenCV (pulled in by the serving plugin) needs these system libraries.
RUN apt-get update \
 && apt-get install -y --no-install-recommends libgl1 libglib2.0-0 libgomp1 \
 && rm -rf /var/lib/apt/lists/*

# PaddlePaddle is held at 3.2.0: a bare latest (3.3.x) crashed PaddleOCR
# 3.7.0 on CPU when this was written.
RUN python -m pip install --no-cache-dir paddlepaddle==3.2.0 paddleocr==3.7.0 \
 && paddlex --install serving -y

COPY ocr_config.yaml /app/ocr_config.yaml

EXPOSE 8080
CMD ["paddlex", "--serve", "--pipeline", "/app/ocr_config.yaml", "--device", "cpu", "--host", "0.0.0.0", "--port", "8080"]
