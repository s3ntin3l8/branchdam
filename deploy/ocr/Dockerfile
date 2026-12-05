# Pinned PaddleOCR serving engine for branchDAM's opt-in OCR feature
# (docs/ocr.md). Published as ghcr.io/s3ntin3l8/branchdam-ocr by
# .github/workflows/ocr-image.yml and pulled by compose.yaml's `ocr` profile;
# there is no official image for the plain OCR pipeline, so this builds one
# from PaddleOCR's documented PaddleX serving commands.
#
# The build context is the repository root (the shared docker-publish
# workflow always builds from `.`), so paths below are repo-relative:
#   docker build -f deploy/ocr/Dockerfile .
#
# The base image is pinned by digest (the manifest list, so both linux/amd64
# and linux/arm64 resolve) and the engine packages below by exact version, so
# two builds of the same commit get the same engine and response shape. The
# `paddlex[serving]` extra still resolves its own serving dependencies
# (uvicorn, fastapi, starlette, aiohttp, ...) from open ranges, so their
# versions can drift between builds; the base image and the engine packages
# are what pin the response shape.
# `paddlex[serving]==3.7.2` is what `paddlex --install serving` would install,
# minus its build-time resolution of the plugin version. Models are not baked
# in; the first start downloads them into /root/.paddlex (mount it as a
# volume).
FROM python:3.12-slim@sha256:5b5fe805d367f8f5a359ded6ab2652b7f9a206453ee6ee789c0045ba6ec15016

# OpenCV (pulled in by the serving plugin) needs these system libraries.
RUN apt-get update \
 && apt-get install -y --no-install-recommends libgl1 libglib2.0-0 libgomp1 \
 && rm -rf /var/lib/apt/lists/*

# PaddlePaddle is held at 3.2.0: a bare latest (3.3.x) crashed PaddleOCR
# 3.7.0 on CPU when this was written. paddleocr 3.7.0 declares
# paddlex[ocr-core]>=3.7.0,<3.8.0; pinning paddlex 3.7.2 here also pins the
# serving plugin instead of letting `paddlex --install serving` resolve it.
RUN python -m pip install --no-cache-dir \
      paddlepaddle==3.2.0 \
      paddleocr==3.7.0 \
      "paddlex[serving]==3.7.2"

COPY deploy/ocr/ocr_config.yaml /app/ocr_config.yaml

EXPOSE 8080
CMD ["paddlex", "--serve", "--pipeline", "/app/ocr_config.yaml", "--device", "cpu", "--host", "0.0.0.0", "--port", "8080"]
