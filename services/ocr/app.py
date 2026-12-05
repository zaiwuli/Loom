"""Loom OCR sidecar service.

Lightweight on-demand OCR HTTP server using RapidOCR (ONNX Runtime CPU).
Start only when needed via `docker compose --profile ocr up -d`.
"""

import gc
import io
import os
import threading
import time
from typing import Any

from fastapi import FastAPI, File, HTTPException, UploadFile
from PIL import Image
from rapidocr_onnxruntime import RapidOCR

app = FastAPI(title="Loom OCR", version="0.1.0")

_lock = threading.Lock()
_engine: RapidOCR | None = None
_last_used: float = 0.0
IDLE_UNLOAD_SECONDS = int(os.getenv("LOOM_OCR_IDLE_UNLOAD_SEC", "600"))
MAX_IMAGE_BYTES = int(os.getenv("LOOM_OCR_MAX_BYTES", str(10 * 1024 * 1024)))


def _run_ocr(img: Image.Image) -> list[str]:
    """Serialize ONNX inference and idle-tracking under a single lock."""
    global _engine, _last_used
    with _lock:
        if _engine is None:
            _engine = RapidOCR()
        result, _ = _engine(img)
        _last_used = time.monotonic()

    lines: list[str] = []
    if result:
        for item in result:
            if len(item) >= 2 and item[1]:
                lines.append(str(item[1]).strip())
    return lines


def _idle_reaper() -> None:
    """Release ONNX session memory after prolonged idle periods."""
    global _engine
    if IDLE_UNLOAD_SECONDS <= 0:
        return
    while True:
        time.sleep(60)
        released = False
        with _lock:
            if _engine is not None and (time.monotonic() - _last_used) >= IDLE_UNLOAD_SECONDS:
                _engine = None
                released = True
        if released:
            gc.collect()


threading.Thread(target=_idle_reaper, daemon=True).start()


@app.get("/health")
def health() -> dict[str, Any]:
    return {"ok": True, "service": "loom-ocr", "model_loaded": _engine is not None}


@app.post("/ocr")
def recognize(file: UploadFile = File(...)) -> dict[str, Any]:
    # Sync handler runs in FastAPI's threadpool so CPU inference never blocks /health.
    data = file.file.read(MAX_IMAGE_BYTES + 1)
    if not data:
        raise HTTPException(status_code=400, detail="empty image")
    if len(data) > MAX_IMAGE_BYTES:
        raise HTTPException(status_code=413, detail="image too large")

    try:
        img = Image.open(io.BytesIO(data)).convert("RGB")
    except Exception as exc:
        raise HTTPException(status_code=400, detail=f"invalid image: {exc}") from exc

    lines = _run_ocr(img)
    return {
        "ok": True,
        "lines": lines,
        "text": "\n".join(lines),
    }
