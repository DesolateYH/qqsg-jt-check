import uvicorn
from fastapi import FastAPI, UploadFile, File, Form
from paddleocr import PaddleOCR
import numpy as np
import cv2
import io
import os

app = FastAPI()

# Initialize PaddleOCR
# use_angle_cls=True: Detect rotation (optional for game screenshots usually not needed but good to have)
# lang="ch": Chinese
# use_gpu: Set to True if you have installed paddlepaddle-gpu
print("Initializing PaddleOCR...")

# You can point to your fine-tuned model directories here later
# rec_model_dir='./inference/rec_finetune/'
# Disable doc unwarping and orientation to avoid file locks and speed up
ocr = PaddleOCR(
    use_textline_orientation=False, 
    lang="ch", 
    enable_mkldnn=False,
    use_doc_orientation_classify=False,
    use_doc_unwarping=False,
    ocr_version='PP-OCRv5',
    # Adjusted thresholds for better small text detection (e.g. '1')
        text_det_thresh=0.05,       # Extremely low threshold to catch faint text
        text_det_box_thresh=0.2,    # Low box threshold
        text_det_unclip_ratio=2.0,  # Expand boxes more
        # drop_score=0.01,            # Remove invalid argument
    )  

print("PaddleOCR Initialized.")

SCALE_FACTOR = 2.0
KERNEL_2x2 = np.ones((2, 2), np.uint8)

# Game screenshots use a single dark background, so the inverted-grayscale
# pass buys very little and roughly doubles latency. Flip to True if you
# start seeing missed rows on light-background sources.
ENABLE_SECONDARY_PASS = False


def _extract_from_result(result, scale_factor):
    """Flatten a PaddleOCR result into a list of {text, confidence, box} dicts."""
    out = []
    if not isinstance(result, list):
        return out
    for res_item in result:
        if isinstance(res_item, dict):
            rec_texts = res_item.get('rec_texts', [])
            rec_scores = res_item.get('rec_scores', [])
            rec_boxes = res_item.get('rec_boxes', [])
            for i, text in enumerate(rec_texts):
                confidence = rec_scores[i] if i < len(rec_scores) else 0.0
                raw_box = rec_boxes[i].tolist() if i < len(rec_boxes) and hasattr(rec_boxes[i], 'tolist') else []
                if isinstance(raw_box, list) and len(raw_box) == 4 and isinstance(raw_box[0], (int, float)):
                    x1, y1, x2, y2 = raw_box
                    box = [
                        [x1 / scale_factor, y1 / scale_factor],
                        [x2 / scale_factor, y1 / scale_factor],
                        [x2 / scale_factor, y2 / scale_factor],
                        [x1 / scale_factor, y2 / scale_factor],
                    ]
                elif isinstance(raw_box, list):
                    box = []
                    for pt in raw_box:
                        if isinstance(pt, list) and len(pt) == 2:
                            box.append([pt[0] / scale_factor, pt[1] / scale_factor])
                        else:
                            box.append(pt)
                else:
                    box = raw_box
                out.append({"text": text, "confidence": float(confidence), "box": box})
        elif isinstance(res_item, list):
            for line in res_item:
                if len(line) >= 2:
                    text = line[1][0]
                    confidence = line[1][1]
                    raw_box = line[0]
                    box = []
                    for pt in raw_box:
                        if isinstance(pt, list) and len(pt) == 2:
                            box.append([pt[0] / scale_factor, pt[1] / scale_factor])
                        else:
                            box.append(pt)
                    out.append({"text": text, "confidence": float(confidence), "box": box})
    return out


def _preprocess(gray, scale_factor=SCALE_FACTOR):
    h, w = gray.shape
    resized = cv2.resize(gray, (int(w * scale_factor), int(h * scale_factor)), interpolation=cv2.INTER_LINEAR)
    dilated = cv2.dilate(resized, KERNEL_2x2, iterations=1)
    return cv2.cvtColor(dilated, cv2.COLOR_GRAY2BGR)


def _box_rect(box):
    xs = [pt[0] for pt in box if isinstance(pt, list) and len(pt) >= 2]
    ys = [pt[1] for pt in box if isinstance(pt, list) and len(pt) >= 2]
    if not xs or not ys:
        return None
    return (min(xs), min(ys), max(xs), max(ys))


def _iou(a, b):
    ax1, ay1, ax2, ay2 = a
    bx1, by1, bx2, by2 = b
    ix1 = max(ax1, bx1)
    iy1 = max(ay1, by1)
    ix2 = min(ax2, bx2)
    iy2 = min(ay2, by2)
    if ix2 <= ix1 or iy2 <= iy1:
        return 0.0
    inter = (ix2 - ix1) * (iy2 - iy1)
    area_a = max(0.0, (ax2 - ax1)) * max(0.0, (ay2 - ay1))
    area_b = max(0.0, (bx2 - bx1)) * max(0.0, (by2 - by1))
    union = area_a + area_b - inter
    if union <= 0:
        return 0.0
    return inter / union


def _merge_items(primary, secondary, iou_thresh=0.5):
    """
    Merge items from a secondary pass into the primary list. For each secondary
    item, if it has a high-IoU twin in primary, keep whichever has higher
    confidence; otherwise append it. Preserves primary ordering.
    """
    if not secondary:
        return primary
    primary_rects = [(_box_rect(it["box"]), it) for it in primary]
    merged = list(primary)
    for sec in secondary:
        sec_rect = _box_rect(sec["box"])
        if sec_rect is None:
            merged.append(sec)
            continue
        matched_idx = -1
        best_iou = 0.0
        for idx, (prect, _) in enumerate(primary_rects):
            if prect is None:
                continue
            iou = _iou(prect, sec_rect)
            if iou > best_iou:
                best_iou = iou
                matched_idx = idx
        if best_iou >= iou_thresh and matched_idx >= 0:
            pitem = primary_rects[matched_idx][1]
            if sec["confidence"] > pitem["confidence"]:
                merged[matched_idx] = sec
                primary_rects[matched_idx] = (sec_rect, sec)
        else:
            merged.append(sec)
    return merged


@app.post("/ocr")
async def perform_ocr(file: UploadFile = File(...)):
    """
    Receives an image file and returns the recognized text.

    Runs detection+recognition twice with complementary preprocessing
    (max-channel grayscale, plus an inverted-max-channel pass that handles
    dark text on light backgrounds). Results are merged by IoU so each
    visible text region surfaces exactly once with the highest-confidence
    transcription.
    """
    try:
        contents = await file.read()
        nparr = np.frombuffer(contents, np.uint8)
        img = cv2.imdecode(nparr, cv2.IMREAD_COLOR)

        if img is None:
            return {"status": "error", "message": "Invalid image data"}

        # Primary pass: max-channel grayscale (good for light text on dark).
        gray_max = np.max(img, axis=2)
        primary_result = ocr.ocr(_preprocess(gray_max))
        extracted_data = _extract_from_result(primary_result, SCALE_FACTOR)

        if ENABLE_SECONDARY_PASS:
            try:
                gray_inv = 255 - gray_max
                secondary_result = ocr.ocr(_preprocess(gray_inv))
                secondary_items = _extract_from_result(secondary_result, SCALE_FACTOR)
                extracted_data = _merge_items(extracted_data, secondary_items)
            except Exception as sec_err:
                print(f"secondary OCR pass failed: {sec_err}")

        return {"status": "success", "data": extracted_data}

    except Exception as e:
        import traceback
        traceback.print_exc()
        return {"status": "error", "message": str(e)}


@app.post("/ocr/digits")
async def perform_ocr_digits(file: UploadFile = File(...), whitelist: str = Form("0123456789")):
    """
    Digits-specialized endpoint: same preprocessing stack but the output is
    post-filtered to the whitelist characters. Intended to be called with a
    cropped image of the number column to recover from digit misreads (e.g.
    'O' instead of '0', 'l' instead of '1').
    """
    try:
        contents = await file.read()
        nparr = np.frombuffer(contents, np.uint8)
        img = cv2.imdecode(nparr, cv2.IMREAD_COLOR)
        if img is None:
            return {"status": "error", "message": "Invalid image data"}

        gray = np.max(img, axis=2)
        result = ocr.ocr(_preprocess(gray))

        allowed = set(whitelist) if whitelist else set("0123456789")
        extracted_data = []
        if isinstance(result, list):
            for res_item in result:
                if isinstance(res_item, dict):
                    rec_texts = res_item.get('rec_texts', [])
                    rec_scores = res_item.get('rec_scores', [])
                    for i, text in enumerate(rec_texts):
                        confidence = rec_scores[i] if i < len(rec_scores) else 0.0
                        filtered = ''.join(ch for ch in text if ch in allowed)
                        if not filtered:
                            continue
                        extracted_data.append({
                            "text": filtered,
                            "confidence": float(confidence),
                            "box": []
                        })
                elif isinstance(res_item, list):
                    for line in res_item:
                        if len(line) >= 2:
                            text = line[1][0]
                            confidence = line[1][1]
                            filtered = ''.join(ch for ch in text if ch in allowed)
                            if not filtered:
                                continue
                            extracted_data.append({
                                "text": filtered,
                                "confidence": float(confidence),
                                "box": []
                            })

        # Pick the best candidate: longest-then-highest-confidence tends to be right.
        if extracted_data:
            extracted_data.sort(key=lambda d: (len(d["text"]), d["confidence"]), reverse=True)

        return {"status": "success", "data": extracted_data}

    except Exception as e:
        import traceback
        traceback.print_exc()
        return {"status": "error", "message": str(e)}


if __name__ == "__main__":
    # Run server on port 8000
    uvicorn.run(app, host="127.0.0.1", port=8000)
