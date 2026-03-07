package ocr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"
)

// OCRClient handles communication with the Python OCR service
type OCRClient struct {
	Endpoint string
	Client   *http.Client
}

// NewOCRClient creates a new client. Default endpoint is "http://127.0.0.1:8000/ocr"
func NewOCRClient(endpoint string) *OCRClient {
	if endpoint == "" {
		endpoint = "http://127.0.0.1:8000/ocr"
	}
	return &OCRClient{
		Endpoint: endpoint,
		Client: &http.Client{
			Timeout: 120 * time.Second,
		},
	}
}

// OCRResponse matches the JSON response from the Python server
type OCRResponse struct {
	Status  string          `json:"status"`
	Message string          `json:"message,omitempty"`
	Data    []OCRResultItem `json:"data,omitempty"`
}

type OCRResultItem struct {
	Text       string      `json:"text"`
	Confidence float64     `json:"confidence"`
	Box        [][]float64 `json:"box"`
}

// Recognize sends image bytes to the OCR server and returns the structured response
func (c *OCRClient) Recognize(imgData []byte) (*OCRResponse, error) {
	// Create multipart body
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	// Add file field
	part, err := writer.CreateFormFile("file", "image.png")
	if err != nil {
		return nil, fmt.Errorf("create form file error: %w", err)
	}
	if _, err := io.Copy(part, bytes.NewReader(imgData)); err != nil {
		return nil, fmt.Errorf("copy file data error: %w", err)
	}

	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close writer error: %w", err)
	}

	// Send request
	req, err := http.NewRequest("POST", c.Endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("create request error: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http request error: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server returned status: %d", resp.StatusCode)
	}

	// Parse response
	var ocrResp OCRResponse
	if err := json.NewDecoder(resp.Body).Decode(&ocrResp); err != nil {
		return nil, fmt.Errorf("decode json error: %w", err)
	}

	if ocrResp.Status != "success" {
		return &ocrResp, fmt.Errorf("ocr server error: %s", ocrResp.Message)
	}

	return &ocrResp, nil
}
