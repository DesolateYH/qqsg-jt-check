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
    ocr_version='PP-OCRv4',
    # Adjusted thresholds for better small text detection (e.g. '1')
        text_det_thresh=0.05,       # Extremely low threshold to catch faint text
        text_det_box_thresh=0.2,    # Low box threshold
        text_det_unclip_ratio=2.0,  # Expand boxes more
        # drop_score=0.01,            # Remove invalid argument
    )  

print("PaddleOCR Initialized.")

@app.post("/ocr")
async def perform_ocr(file: UploadFile = File(...)):
    """
    Receives an image file and returns the recognized text.
    """
    try:
        # Read image file
        contents = await file.read()
        nparr = np.frombuffer(contents, np.uint8)
        img = cv2.imdecode(nparr, cv2.IMREAD_COLOR)

        if img is None:
            return {"error": "Invalid image data"}

        # Preprocessing: Use Max Channel for Grayscale
        # This is better for colored text (e.g. Blue/Cyan) on dark background,
        # as standard RGB2GRAY (0.299R + 0.587G + 0.114B) makes Blue very dark.
        # np.max picks the brightest channel, preserving the text intensity.
        gray = np.max(img, axis=2)

        # Upscale image 5x to improve recognition of small digits
        # Using INTER_LINEAR for potentially sharper edges on text than Cubic
        scale_factor = 5.0
        h, w = gray.shape
        img_large = cv2.resize(gray, (int(w * scale_factor), int(h * scale_factor)), interpolation=cv2.INTER_LINEAR)

        # Dilation to thicken thin digits (1, 3, 7) which might be missed
        # Since we upscaled 3x, we can use a slightly larger kernel or keep 2x2
        kernel = np.ones((2, 2), np.uint8)
        img_processed = cv2.dilate(img_large, kernel, iterations=1)

        # Run OCR
        # Convert back to BGR for PaddleOCR which expects 3 channels
        img_processed_bgr = cv2.cvtColor(img_processed, cv2.COLOR_GRAY2BGR)
        
        # Run OCR
        result = ocr.ocr(img_processed_bgr)
        print(f"OCR Result: {result}") # Debug print

        # Result structure: [[[[x1,y1],[x2,y2],[x3,y3],[x4,y4]], ("text", confidence)], ...]
        # We will extract text and confidence
        
        extracted_data = []
        
        # New PaddleX/PaddleOCR return format is a list of dicts, not list of lists
        if isinstance(result, list):
            for res_item in result:
                # Check if it's the new format (dict)
                if isinstance(res_item, dict):
                    # Handle new PaddleX format
                    rec_texts = res_item.get('rec_texts', [])
                    rec_scores = res_item.get('rec_scores', [])
                    rec_boxes = res_item.get('rec_boxes', [])
                    
                    for i, text in enumerate(rec_texts):
                        confidence = rec_scores[i] if i < len(rec_scores) else 0.0
                        # rec_boxes might be numpy array, convert to list
                        raw_box = rec_boxes[i].tolist() if i < len(rec_boxes) and hasattr(rec_boxes[i], 'tolist') else []
                        
                        # Normalize to 4-point polygon if it is 4 numbers (xmin, ymin, xmax, ymax)
                        # Go client expects [][]float64 (list of points)
                        if isinstance(raw_box, list) and len(raw_box) == 4 and isinstance(raw_box[0], (int, float)):
                            x1, y1, x2, y2 = raw_box
                            # Scale back down
                            box = [
                                [x1 / scale_factor, y1 / scale_factor], 
                                [x2 / scale_factor, y1 / scale_factor], 
                                [x2 / scale_factor, y2 / scale_factor], 
                                [x1 / scale_factor, y2 / scale_factor]
                            ]
                        else:
                             # Handle list of points format [[x1,y1], ...]
                            if isinstance(raw_box, list):
                                box = []
                                for pt in raw_box:
                                    if isinstance(pt, list) and len(pt) == 2:
                                        box.append([pt[0] / scale_factor, pt[1] / scale_factor])
                                    else:
                                        box.append(pt)
                            else:
                                box = raw_box
                        
                        extracted_data.append({
                            "text": text,
                            "confidence": float(confidence),
                            "box": box
                        })
                # Check for legacy format (list of lists)
                elif isinstance(res_item, list):
                     for line in res_item:
                        if len(line) >= 2:
                            text = line[1][0]
                            confidence = line[1][1]
                            raw_box = line[0]
                            
                            # Scale box back down
                            box = []
                            for pt in raw_box:
                                if isinstance(pt, list) and len(pt) == 2:
                                    box.append([pt[0] / scale_factor, pt[1] / scale_factor])
                                else:
                                    box.append(pt)

                            extracted_data.append({
                                "text": text,
                                "confidence": float(confidence),
                                "box": box
                            })

        return {"status": "success", "data": extracted_data}

    except Exception as e:
        import traceback
        traceback.print_exc()
        return {"status": "error", "message": str(e)}

if __name__ == "__main__":
    # Run server on port 8000
    uvicorn.run(app, host="127.0.0.1", port=8000)
