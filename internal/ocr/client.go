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
			Timeout: 10 * time.Minute,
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
	return c.postImage(c.Endpoint, imgData, nil)
}

// RecognizeDigits posts to the /ocr/digits companion endpoint with a digit
// whitelist. Returns filtered candidates sorted server-side with the best
// match first. The caller is expected to have cropped the image to a
// single number region.
func (c *OCRClient) RecognizeDigits(imgData []byte) (*OCRResponse, error) {
	endpoint := c.Endpoint
	if len(endpoint) > 0 && endpoint[len(endpoint)-1] == '/' {
		endpoint = endpoint[:len(endpoint)-1]
	}
	// Swap /ocr for /ocr/digits on the server.
	endpoint += "/digits"
	return c.postImage(endpoint, imgData, map[string]string{"whitelist": "0123456789"})
}

func (c *OCRClient) postImage(endpoint string, imgData []byte, extraFields map[string]string) (*OCRResponse, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	part, err := writer.CreateFormFile("file", "image.png")
	if err != nil {
		return nil, fmt.Errorf("create form file error: %w", err)
	}
	if _, err := io.Copy(part, bytes.NewReader(imgData)); err != nil {
		return nil, fmt.Errorf("copy file data error: %w", err)
	}
	for k, v := range extraFields {
		if err := writer.WriteField(k, v); err != nil {
			return nil, fmt.Errorf("write form field %s: %w", k, err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close writer error: %w", err)
	}

	req, err := http.NewRequest("POST", endpoint, body)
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
		errBody, _ := io.ReadAll(resp.Body)
		snippet := string(errBody)
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return nil, fmt.Errorf("server returned status %d: %s", resp.StatusCode, snippet)
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response body error: %w", err)
	}

	var ocrResp OCRResponse
	if err := json.Unmarshal(respBody, &ocrResp); err != nil {
		snippet := string(respBody)
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return nil, fmt.Errorf("decode json error: %w, response: %s", err, snippet)
	}

	if ocrResp.Status != "success" {
		return &ocrResp, fmt.Errorf("ocr server error: %s", ocrResp.Message)
	}

	return &ocrResp, nil
}
