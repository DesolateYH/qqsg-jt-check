import requests
import os

# Server URL
url = "http://127.0.0.1:8000/ocr"

# Path to the image file
# Trying to find an image in the parent directory or use a default one
image_path = os.path.abspath(os.path.join(os.path.dirname(__file__), "../0210_2337.png"))

if not os.path.exists(image_path):
    print(f"Image not found at {image_path}, please update the image_path variable.")
    # Fallback to looking for any jpg/png in current dir if specific file not found
    for file in os.listdir("."):
        if file.endswith(".png") or file.endswith(".jpg"):
            image_path = file
            break

if not os.path.exists(image_path):
    print("No image file found to test.")
    exit(1)

print(f"Sending image: {image_path}")

try:
    with open(image_path, 'rb') as f:
        # The key 'file' must match the parameter name in the FastAPI server:
        # async def perform_ocr(file: UploadFile = File(...)):
        files = {'file': f}
        response = requests.post(url, files=files)

    if response.status_code == 200:
        print("Response from server:")
        import json
        print(json.dumps(response.json(), indent=2, ensure_ascii=False))
    else:
        print(f"Error: {response.status_code}")
        print(response.text)

except requests.exceptions.ConnectionError:
    print("Could not connect to the server. Is it running?")
    print("Run 'python ocr_server.py' in another terminal first.")
