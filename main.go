package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/otiai10/gosseract/v2"
)

type Receipt struct {
	ID               int    `json:"id"`
	Date             string `json:"date"`
	Time             string `json:"time"`
	Vendor           string `json:"vendor"`
	Total            int    `json:"total"`
	TransactionID    string `json:"transaction_id,omitempty"`
	Recipient        string `json:"recipient,omitempty"`
	NeedsManualInput bool   `json:"needs_manual_input"`
	RawText          string `json:"raw_text"`
}

var counter = 1

func main() {
	http.HandleFunc("/upload", uploadHandler)
	fmt.Println("Server running on :8080")
	log.Fatal(http.ListenAndServe(":8080", nil))
}

func uploadHandler(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(50 << 20); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	files := r.MultipartForm.File["images"]
	if len(files) == 0 {
		http.Error(w, "No images uploaded", http.StatusBadRequest)
		return
	}

	client := gosseract.NewClient()
	defer client.Close()

	var receipts []Receipt

	for _, fileHeader := range files {
		file, err := fileHeader.Open()
		if err != nil {
			log.Println("Failed to open file:", err)
			continue
		}

		tempPath := filepath.Join(os.TempDir(), fileHeader.Filename)
		out, _ := os.Create(tempPath)
		io.Copy(out, file)
		file.Close()
		out.Close()

		// Multi-pass OCR strategy
		allText := performMultiPassOCR(client, tempPath)
		log.Printf("Combined OCR:\n%s\n---\n", allText)

		// Parse receipt
		receipt := parseGPayReceipt(allText)
		receipt.ID = counter
		counter++

		receipts = append(receipts, receipt)
		os.Remove(tempPath)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(receipts)
}

func performMultiPassOCR(client *gosseract.Client, imagePath string) string {
	var results []string

	// Pass 1: Full image with default settings
	client.SetImage(imagePath)
	if text, err := client.Text(); err == nil {
		results = append(results, text)
	}

	// Pass 2: Upscaled image (2x) with high contrast
	upscaled := upscaleAndEnhance(imagePath, 2.0)
	if upscaled != "" {
		client.SetImage(upscaled)
		client.SetPageSegMode(gosseract.PSM_AUTO)
		if text, err := client.Text(); err == nil && len(text) > 50 {
			results = append(results, "ENHANCED:\n"+text)
		}
		os.Remove(upscaled)
	}

	// Pass 3: Amount region specifically (3x upscale, extreme preprocessing)
	amountCrop := extractAndEnhanceAmountRegion(imagePath)
	if amountCrop != "" {
		client.SetImage(amountCrop)
		client.SetPageSegMode(gosseract.PSM_SINGLE_LINE)
		client.SetVariable("tessedit_char_whitelist", "₹Rs0123456789 ")
		if text, err := client.Text(); err == nil && text != "" {
			results = append(results, "AMOUNT_ENHANCED:\n"+text)
		}
		os.Remove(amountCrop)
		client.SetPageSegMode(gosseract.PSM_AUTO)
		client.SetVariable("tessedit_char_whitelist", "")
	}

	return strings.Join(results, "\n\n---\n\n")
}

func upscaleAndEnhance(inputPath string, scale float64) string {
	file, err := os.Open(inputPath)
	if err != nil {
		return ""
	}
	defer file.Close()

	img, _, err := image.Decode(file)
	if err != nil {
		return ""
	}

	bounds := img.Bounds()
	newW := int(float64(bounds.Dx()) * scale)
	newH := int(float64(bounds.Dy()) * scale)

	// Upscale using nearest neighbor (fast)
	upscaled := image.NewRGBA(image.Rect(0, 0, newW, newH))
	for y := 0; y < newH; y++ {
		for x := 0; x < newW; x++ {
			srcX := int(float64(x) / scale)
			srcY := int(float64(y) / scale)
			upscaled.Set(x, y, img.At(srcX, srcY))
		}
	}

	// Apply sharpening and contrast
	enhanced := sharpenAndContrast(upscaled)

	outPath := filepath.Join(os.TempDir(), "upscaled.png")
	outFile, _ := os.Create(outPath)
	defer outFile.Close()
	png.Encode(outFile, enhanced)

	return outPath
}

func sharpenAndContrast(img *image.RGBA) *image.Gray {
	bounds := img.Bounds()
	gray := image.NewGray(bounds)

	// Convert to grayscale with enhanced contrast
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := color.GrayModel.Convert(img.At(x, y)).(color.Gray)

			// Increase contrast dramatically
			val := float64(c.Y)
			val = (val-128)*2.0 + 128 // 2x contrast
			if val < 0 {
				val = 0
			}
			if val > 255 {
				val = 255
			}

			gray.SetGray(x, y, color.Gray{Y: uint8(val)})
		}
	}

	return gray
}

func extractAndEnhanceAmountRegion(inputPath string) string {
	file, err := os.Open(inputPath)
	if err != nil {
		return ""
	}
	defer file.Close()

	img, _, err := image.Decode(file)
	if err != nil {
		return ""
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()

	// GPay amount location: 18-40% from top, center 50%
	cropRect := image.Rect(w/4, h*18/100, 3*w/4, h*40/100)

	// Extract crop
	cropped := image.NewRGBA(image.Rect(0, 0, cropRect.Dx(), cropRect.Dy()))
	draw.Draw(cropped, cropped.Bounds(), img, cropRect.Min, draw.Src)

	// Upscale 3x
	newW := cropRect.Dx() * 3
	newH := cropRect.Dy() * 3
	upscaled := image.NewRGBA(image.Rect(0, 0, newW, newH))

	for y := 0; y < newH; y++ {
		for x := 0; x < newW; x++ {
			srcX := x / 3
			srcY := y / 3
			upscaled.Set(x, y, cropped.At(srcX, srcY))
		}
	}

	// Apply extreme preprocessing
	processed := applyExtremePreprocessing(upscaled)

	outPath := filepath.Join(os.TempDir(), "amount_enhanced.png")
	outFile, _ := os.Create(outPath)
	defer outFile.Close()
	png.Encode(outFile, processed)

	return outPath
}

func applyExtremePreprocessing(img *image.RGBA) *image.Gray {
	bounds := img.Bounds()

	// Step 1: Convert to grayscale
	gray := image.NewGray(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			gray.Set(x, y, color.GrayModel.Convert(img.At(x, y)))
		}
	}

	// Step 2: Calculate Otsu's threshold
	histogram := make([]int, 256)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := gray.GrayAt(x, y)
			histogram[c.Y]++
		}
	}

	total := bounds.Dx() * bounds.Dy()
	sum := 0.0
	for i := 0; i < 256; i++ {
		sum += float64(i * histogram[i])
	}

	sumB := 0.0
	wB := 0
	maximum := 0.0
	threshold := uint8(0)

	for i := 0; i < 256; i++ {
		wB += histogram[i]
		if wB == 0 {
			continue
		}
		wF := total - wB
		if wF == 0 {
			break
		}

		sumB += float64(i * histogram[i])
		mB := sumB / float64(wB)
		mF := (sum - sumB) / float64(wF)

		between := float64(wB) * float64(wF) * math.Pow(mB-mF, 2)

		if between > maximum {
			maximum = between
			threshold = uint8(i)
		}
	}

	// Step 3: Apply binary threshold
	binary := image.NewGray(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := gray.GrayAt(x, y)
			if c.Y > threshold {
				binary.SetGray(x, y, color.Gray{Y: 255})
			} else {
				binary.SetGray(x, y, color.Gray{Y: 0})
			}
		}
	}

	return binary
}

func parseGPayReceipt(text string) Receipt {
	receipt := Receipt{
		RawText:          text,
		NeedsManualInput: false,
	}

	// Extract Date and Time
	dateTimeRe := regexp.MustCompile(`(\d{1,2}\s*[A-Za-z]{3,9}\s+\d{4})[,\s]*(\d{1,2}:\d{2}\s*(?:am|pm|AM|PM))`)
	if matches := dateTimeRe.FindStringSubmatch(text); len(matches) >= 3 {
		receipt.Date = matches[1]
		receipt.Time = strings.ToLower(matches[2])
	}

	// Extract Vendor
	fromRe := regexp.MustCompile(`(?i)from[:\s]+([a-zA-Z\s]+?)(?:\s*\(|\s*\+91|\s*\n)`)
	if matches := fromRe.FindStringSubmatch(text); len(matches) >= 2 {
		receipt.Vendor = strings.TrimSpace(matches[1])
		receipt.Vendor = strings.Title(strings.ToLower(receipt.Vendor))
	}

	// Extract Recipient
	toRe := regexp.MustCompile(`(?i)to:\s*([A-Z][A-Za-z\s]+)`)
	if matches := toRe.FindStringSubmatch(text); len(matches) >= 2 {
		receipt.Recipient = strings.TrimSpace(matches[1])
	}

	// Extract UPI Transaction ID
	upiRe := regexp.MustCompile(`(?i)UPI transaction ID\s*(\d+)`)
	if matches := upiRe.FindStringSubmatch(text); len(matches) >= 2 {
		receipt.TransactionID = matches[1]
	}

	// Extract Amount
	receipt.Total = extractAmount(text)

	if receipt.Total == 0 {
		receipt.NeedsManualInput = true
	}

	return receipt
}

func extractAmount(text string) int {
	// Priority 1: Check ENHANCED section (upscaled full image)
	enhancedRe := regexp.MustCompile(`(?s)ENHANCED:(.*?)(?:---|$)`)
	if matches := enhancedRe.FindStringSubmatch(text); len(matches) >= 2 {
		enhancedText := matches[1]

		// Look for standalone number between sender/recipient info and "Completed"
		lines := strings.Split(enhancedText, "\n")
		startLookingAfterLine := 0

		// Find where to start looking (after "To" or "From" line)
		for i, line := range lines {
			lower := strings.ToLower(strings.TrimSpace(line))
			if strings.HasPrefix(lower, "to ") || strings.HasPrefix(lower, "from ") {
				startLookingAfterLine = i
				break
			}
		}

		var candidates []int
		var candidateLines []string

		for i, line := range lines {
			if i <= startLookingAfterLine {
				continue
			}

			trim := strings.TrimSpace(line)
			lower := strings.ToLower(trim)

			// Stop at "Completed"
			if strings.Contains(lower, "completed") {
				break
			}

			// Skip lines with these keywords
			if len(trim) == 0 || len(trim) > 20 ||
				strings.Contains(lower, "bank") ||
				strings.Contains(lower, "transaction") ||
				strings.Contains(lower, "google") ||
				strings.Contains(lower, "pay") ||
				strings.Contains(lower, "upi") ||
				strings.Contains(lower, "intent") ||
				strings.Contains(trim, "@") ||
				strings.Contains(trim, "+91") {
				continue
			}

			// Try to extract numbers, handling OCR errors
			// Common OCR mistakes: O->0, l->1, I->1, [->1, o->0
			normalized := strings.ReplaceAll(trim, "O", "0")
			normalized = strings.ReplaceAll(normalized, "o", "0")
			normalized = strings.ReplaceAll(normalized, "l", "1")
			normalized = strings.ReplaceAll(normalized, "I", "1")
			normalized = strings.ReplaceAll(normalized, "[", "1")
			normalized = strings.ReplaceAll(normalized, "]", "1")

			// Check if line is mostly a number after normalization
			cleaned := regexp.MustCompile(`[^\d]`).ReplaceAllString(normalized, "")
			if len(cleaned) >= 2 && len(cleaned) <= 5 {
				if val, err := strconv.Atoi(cleaned); err == nil && val > 0 && val < 100000 {
					candidates = append(candidates, val)
					candidateLines = append(candidateLines, trim)
				}
			}
		}

		// If we found candidates, return the most likely one
		if len(candidates) > 0 {
			// Expand candidates: OCR often adds extra leading digits
			// Try removing first digit to create alternative candidates
			expandedCandidates := make([]int, 0)
			expandedLines := make([]string, 0)

			for i, amount := range candidates {
				expandedCandidates = append(expandedCandidates, amount)
				expandedLines = append(expandedLines, candidateLines[i])

				// If 4-digit ending in 00: 2300 -> 300
				if amount >= 1000 && amount < 10000 && amount%100 == 0 {
					withoutFirst := amount % 1000
					if withoutFirst >= 100 {
						expandedCandidates = append(expandedCandidates, withoutFirst)
						expandedLines = append(expandedLines, candidateLines[i]+" (removed leading digit)")
					}
				}

				// If 3-digit ending in 5 or 0: 215 -> 15, 310 -> 10
				if amount >= 100 && amount < 1000 {
					withoutFirst := amount % 100
					if withoutFirst >= 10 && (withoutFirst%5 == 0) {
						expandedCandidates = append(expandedCandidates, withoutFirst)
						expandedLines = append(expandedLines, candidateLines[i]+" (removed leading digit)")
					}
				}
			}

			// Strategy: Score candidates
			bestIdx := 0
			bestScore := 0

			for i, amount := range expandedCandidates {
				score := 0

				// Prefer round numbers
				if amount%100 == 0 {
					score += 4
				} else if amount%50 == 0 {
					score += 3
				} else if amount%10 == 0 {
					score += 2
				} else if amount%5 == 0 {
					score += 1
				}

				// Strongly prefer typical payment amounts
				if amount >= 10 && amount <= 100 {
					score += 8 // Very common range: 10-100
				} else if amount > 100 && amount <= 500 {
					score += 6 // Common range: 100-500
				} else if amount > 500 && amount < 1000 {
					score += 4 // Less common: 500-1000
				} else if amount >= 1000 && amount < 5000 {
					score += 2 // Larger amounts
				}

				if score > bestScore {
					bestScore = score
					bestIdx = i
				}
			}

			log.Printf("✓ Amount from ENHANCED section: %d (score: %d, original: %s, all: %v)\n",
				expandedCandidates[bestIdx], bestScore, expandedLines[bestIdx], expandedCandidates)
			return expandedCandidates[bestIdx]
		}
	}

	// Priority 2: Currency symbols
	patterns := []string{`₹\s*(\d{1,6})`, `Rs\.?\s*(\d{1,6})`}
	for _, pattern := range patterns {
		re := regexp.MustCompile(pattern)
		if matches := re.FindStringSubmatch(text); len(matches) >= 2 {
			if val, err := strconv.Atoi(matches[1]); err == nil && val > 0 && val < 1000000 {
				log.Printf("✓ Amount via currency: %d\n", val)
				return val
			}
		}
	}

	// Priority 3: Standalone numbers between sender and completed
	lines := strings.Split(text, "\n")
	inZone := false

	for _, line := range lines {
		trim := strings.TrimSpace(line)
		lower := strings.ToLower(trim)

		if strings.Contains(trim, "+91") {
			inZone = true
			continue
		}
		if strings.Contains(lower, "completed") {
			break
		}

		if inZone && len(trim) > 0 && len(trim) < 20 {
			skip := false
			for _, kw := range []string{"bank", "upi", "transaction", "google", "pay", "@", "id"} {
				if strings.Contains(lower, kw) {
					skip = true
					break
				}
			}
			if skip {
				continue
			}

			cleaned := regexp.MustCompile(`[^\d]`).ReplaceAllString(trim, "")
			if len(cleaned) >= 2 && len(cleaned) <= 5 {
				if val, err := strconv.Atoi(cleaned); err == nil && val > 0 && val < 100000 {
					log.Printf("✓ Amount from zone: %d\n", val)
					return val
				}
			}
		}
	}

	log.Printf("❌ Amount not found\n")
	return 0
}
