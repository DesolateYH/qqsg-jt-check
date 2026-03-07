This task requires a Go program that interacts with the game client to scroll, capture screen regions, and extract text using OCR (Optical Character Recognition).

### Prerequisites
*   **GCC**: Required for compiling the Go libraries used for screen capture and OCR.
*   **Tesseract-OCR**: You must have Tesseract installed on your Windows machine to recognize text from the game images.

### Implementation Steps

#### 1. Project Setup
*   Initialize a Go module in `qqsg-jt-check`.
*   Install necessary dependencies:
    *   `github.com/go-vgo/robotgo`: For mouse control (scrolling) and screen capture.
    *   `github.com/otiai10/gosseract/v2`: For text recognition (OCR).

#### 2. Calibration Module
*   Implement a "Calibration Mode" that runs when the program starts.
*   It will ask you to hover your mouse over specific corners of the list columns (Top-Left and Bottom-Right of the "Name" column, and then the "Welfare" column) to record the screen coordinates. This ensures the code works regardless of where your game window is positioned.

#### 3. Automation Logic (The Loop)
*   **Capture**: Take screenshots of the "Name" and "Welfare" column areas based on the calibrated coordinates.
*   **OCR**: Convert the captured images into text strings using Tesseract.
*   **Parse & Store**: Clean the text (remove whitespace/noise), pair the names with their welfare counts, and store them. We will use a "Set" or "Map" data structure to avoid duplicates since scrolling will likely show some repeated rows.
*   **Scroll**: Simulate a mouse wheel scroll down.
*   **Repeat**: Loop this process.

#### 4. Output
*   After the loop finishes (e.g., after a set number of scrolls or when manually stopped), output the final unique list of "Name - Welfare Completion" to the console or a CSV file.

### Note
This solution relies on image recognition, which can sometimes be imperfect depending on the game's font and background. We will add some image preprocessing (like converting to grayscale) to improve accuracy.
