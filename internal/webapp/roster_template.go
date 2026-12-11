package webapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"qqsg-jt-check/internal/model"
)

const (
	glyphSigW = 64
	glyphSigH = 16

	visualMatchMinScore  = 0.82
	visualMatchMinMargin = 0.04
	visualAspectMaxDiff  = 0.25
)

// TemplateMember is one canonical roster member in the editable baseline template.
type TemplateMember struct {
	ID            string    `json:"id"`
	CanonicalName string    `json:"canonical_name"`
	Aliases       []string  `json:"aliases,omitempty"`
	CropFile      string    `json:"crop_file,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// RosterTemplate is the single active baseline roster template used to anchor
// OCR name matching, visual crop matching, and batch completeness checks.
type RosterTemplate struct {
	Version       int              `json:"version"`
	SourceBatchID string           `json:"source_batch_id,omitempty"`
	UpdatedAt     time.Time        `json:"updated_at"`
	Members       []TemplateMember `json:"members"`
}

// TemplateStore persists the baseline roster template and its cropped name PNGs
// alongside records.json without altering records.json itself.
type TemplateStore struct {
	mu       sync.RWMutex
	filePath string
	cropsDir string
	tpl      RosterTemplate
}

// NewTemplateStore creates a TemplateStore anchored next to dataPath.
func NewTemplateStore(dataPath string) *TemplateStore {
	baseDir := filepath.Dir(dataPath)
	return &TemplateStore{
		filePath: filepath.Join(baseDir, "roster_template.json"),
		cropsDir: filepath.Join(baseDir, "roster_template", "crops"),
		tpl: RosterTemplate{
			Version: 1,
			Members: make([]TemplateMember, 0),
		},
	}
}

// CropsDir returns the directory storing member name PNG crops.
func (s *TemplateStore) CropsDir() string {
	return s.cropsDir
}

// Load reads the persisted template JSON. A missing file initializes an empty
// template without error.
func (s *TemplateStore) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, err := os.ReadFile(s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.tpl = RosterTemplate{Version: 1, Members: make([]TemplateMember, 0)}
			return nil
		}
		return err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		s.tpl = RosterTemplate{Version: 1, Members: make([]TemplateMember, 0)}
		return nil
	}
	var tpl RosterTemplate
	if err := json.Unmarshal(b, &tpl); err != nil {
		return err
	}
	if tpl.Version == 0 {
		tpl.Version = 1
	}
	if tpl.Members == nil {
		tpl.Members = make([]TemplateMember, 0)
	}
	s.tpl = tpl
	return nil
}

func (s *TemplateStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.filePath), 0o755); err != nil {
		return err
	}
	if s.tpl.Version == 0 {
		s.tpl.Version = 1
	}
	if s.tpl.Members == nil {
		s.tpl.Members = make([]TemplateMember, 0)
	}
	b, err := json.MarshalIndent(s.tpl, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

func cloneTemplate(src RosterTemplate) RosterTemplate {
	out := RosterTemplate{
		Version:       src.Version,
		SourceBatchID: src.SourceBatchID,
		UpdatedAt:     src.UpdatedAt,
		Members:       make([]TemplateMember, len(src.Members)),
	}
	for i, m := range src.Members {
		cp := m
		if m.Aliases != nil {
			cp.Aliases = append([]string(nil), m.Aliases...)
		}
		out.Members[i] = cp
	}
	return out
}

// Get returns a deep copy of the current template.
func (s *TemplateStore) Get() RosterTemplate {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneTemplate(s.tpl)
}

// HasTemplate reports whether at least one member is configured in the template.
func (s *TemplateStore) HasTemplate() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.tpl.Members) > 0
}

// BuildFromBatch replaces the active template using the records, aliases, and
// capture screenshot of the given batchID.
func (s *TemplateStore) BuildFromBatch(batchID string, store *Store, dataPath string) (RosterTemplate, error) {
	batchID = strings.TrimSpace(batchID)
	if batchID == "" {
		return RosterTemplate{}, fmt.Errorf("批次号不能为空")
	}
	recs := store.RecordsByBatchID(batchID)
	if len(recs) == 0 {
		return RosterTemplate{}, fmt.Errorf("批次 %s 无记录", batchID)
	}

	// Best-effort capture evidence & image loading.
	rowByRecordID := make(map[string]captureRow)
	rowByName := make(map[string]captureRow)
	var captureImg image.Image
	if cf, err := readCapture(captureFilePath(dataPath, batchID)); err == nil {
		for _, r := range cf.Rows {
			if r.RecordID != "" {
				rowByRecordID[r.RecordID] = r
			}
			if r.FinalName != "" {
				if _, exists := rowByName[r.FinalName]; !exists {
					rowByName[r.FinalName] = r
				}
			}
		}
		if imgFile, err := os.Open(captureAssetPath(dataPath, batchID)); err == nil {
			if decoded, _, decErr := image.Decode(imgFile); decErr == nil {
				captureImg = decoded
			}
			_ = imgFile.Close()
		}
	}

	now := time.Now()
	seen := make(map[string]bool, len(recs))
	members := make([]TemplateMember, 0, len(recs))
	keepCrops := make(map[string]bool, len(recs))

	for _, rec := range recs {
		canonical := strings.TrimSpace(rec.Name)
		if canonical == "" {
			continue
		}
		key := normalizeName(canonical)
		if key == "" {
			key = canonical
		}
		if seen[key] {
			continue
		}
		seen[key] = true

		// Gather known aliases for this canonical member.
		aliasSet := make(map[string]bool)
		var aliases []string
		for _, a := range store.ListAliases(canonical, false, 0) {
			if strings.TrimSpace(a.CanonicalName) != canonical {
				continue
			}
			al := strings.TrimSpace(a.AliasName)
			if al == "" {
				continue
			}
			alNorm := normalizeName(al)
			if alNorm == key && al == canonical {
				continue
			}
			if alNorm != "" && alNorm == key {
				continue
			}
			if !aliasSet[al] {
				aliasSet[al] = true
				aliases = append(aliases, al)
			}
		}
		sort.Strings(aliases)

		id := model.NewID()
		cropFile := ""
		if captureImg != nil {
			row, ok := rowByRecordID[rec.ID]
			if !ok {
				row, ok = rowByName[canonical]
			}
			if ok && len(row.NameBox) >= 2 {
				if crop := extractBoxCrop(captureImg, row.NameBox, 2); crop != nil {
					fileName := id + ".png"
					if err := s.writeCropFile(fileName, crop); err == nil {
						cropFile = fileName
						keepCrops[fileName] = true
					}
				}
			}
		}

		members = append(members, TemplateMember{
			ID:            id,
			CanonicalName: canonical,
			Aliases:       aliases,
			CropFile:      cropFile,
			UpdatedAt:     now,
		})
	}

	if len(members) == 0 {
		return RosterTemplate{}, fmt.Errorf("批次 %s 没有有效成员", batchID)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.tpl = RosterTemplate{
		Version:       1,
		SourceBatchID: batchID,
		UpdatedAt:     now,
		Members:       members,
	}
	if err := s.saveLocked(); err != nil {
		return RosterTemplate{}, err
	}
	s.cleanupCropsLocked(keepCrops)
	return cloneTemplate(s.tpl), nil
}

func (s *TemplateStore) writeCropFile(fileName string, img image.Image) error {
	if err := os.MkdirAll(s.cropsDir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(s.cropsDir, fileName)
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (s *TemplateStore) cleanupCropsLocked(keep map[string]bool) {
	entries, err := os.ReadDir(s.cropsDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !keep[e.Name()] {
			_ = os.Remove(filepath.Join(s.cropsDir, e.Name()))
		}
	}
}

// AddMember appends a new member to the baseline template.
func (s *TemplateStore) AddMember(canonicalName string, aliases []string, cropImg image.Image) (TemplateMember, error) {
	canonicalName = strings.TrimSpace(canonicalName)
	if canonicalName == "" {
		return TemplateMember{}, fmt.Errorf("成员名称不能为空")
	}
	norm := memberIdentityKey(canonicalName)

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, m := range s.tpl.Members {
		if memberIdentityKey(m.CanonicalName) == norm {
			return TemplateMember{}, fmt.Errorf("模板中已存在成员：%s", m.CanonicalName)
		}
	}

	id := model.NewID()
	cropFile := ""
	if cropImg != nil {
		fileName := id + ".png"
		if err := s.writeCropFile(fileName, cropImg); err == nil {
			cropFile = fileName
		}
	}

	m := TemplateMember{
		ID:            id,
		CanonicalName: canonicalName,
		Aliases:       dedupAliases(canonicalName, aliases),
		CropFile:      cropFile,
		UpdatedAt:     time.Now(),
	}
	s.tpl.Members = append(s.tpl.Members, m)
	s.tpl.UpdatedAt = time.Now()
	if err := s.saveLocked(); err != nil {
		return TemplateMember{}, err
	}
	return m, nil
}

// UpdateMember edits an existing member's canonical name and aliases.
// When keepOldAsAlias is true and the canonical name changed, the old name is
// retained as an alias so future OCR misreads still map cleanly.
func (s *TemplateStore) UpdateMember(id, canonicalName string, aliases []string, keepOldAsAlias bool) (string, TemplateMember, error) {
	id = strings.TrimSpace(id)
	canonicalName = strings.TrimSpace(canonicalName)
	if id == "" || canonicalName == "" {
		return "", TemplateMember{}, fmt.Errorf("ID 和标准名不能为空")
	}
	newKey := memberIdentityKey(canonicalName)

	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.tpl.Members {
		if s.tpl.Members[i].ID == id {
			idx = i
			continue
		}
		if memberIdentityKey(s.tpl.Members[i].CanonicalName) == newKey {
			return "", TemplateMember{}, fmt.Errorf("成员名与已有成员 %q 冲突", s.tpl.Members[i].CanonicalName)
		}
	}
	if idx < 0 {
		return "", TemplateMember{}, os.ErrNotExist
	}

	oldName := s.tpl.Members[idx].CanonicalName
	mergedAliases := append([]string(nil), aliases...)
	if keepOldAsAlias && oldName != "" && oldName != canonicalName {
		mergedAliases = append(mergedAliases, oldName)
	}

	s.tpl.Members[idx].CanonicalName = canonicalName
	s.tpl.Members[idx].Aliases = dedupAliases(canonicalName, mergedAliases)
	s.tpl.Members[idx].UpdatedAt = time.Now()
	s.tpl.UpdatedAt = time.Now()

	if err := s.saveLocked(); err != nil {
		return "", TemplateMember{}, err
	}
	cp := s.tpl.Members[idx]
	cp.Aliases = append([]string(nil), cp.Aliases...)
	return oldName, cp, nil
}

// DeleteMember removes a member from the template and best-effort deletes its crop PNG.
func (s *TemplateStore) DeleteMember(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("ID 不能为空")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.tpl.Members {
		if s.tpl.Members[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return os.ErrNotExist
	}
	cropFile := s.tpl.Members[idx].CropFile
	s.tpl.Members = append(s.tpl.Members[:idx], s.tpl.Members[idx+1:]...)
	s.tpl.UpdatedAt = time.Now()
	if err := s.saveLocked(); err != nil {
		return err
	}
	if cropFile != "" {
		_ = os.Remove(filepath.Join(s.cropsDir, cropFile))
	}
	return nil
}

// Clear removes all members and crop images from the template.
func (s *TemplateStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.tpl = RosterTemplate{
		Version:   1,
		UpdatedAt: time.Now(),
		Members:   make([]TemplateMember, 0),
	}
	if err := s.saveLocked(); err != nil {
		return err
	}
	s.cleanupCropsLocked(map[string]bool{})
	return nil
}

// BackfillCropIfMissing saves a visual crop for a template member that doesn't
// yet have one (for example, a member added manually by name).
func (s *TemplateStore) BackfillCropIfMissing(canonicalName string, img image.Image, box [][]float64) {
	if img == nil || len(box) < 2 {
		return
	}
	canonicalName = strings.TrimSpace(canonicalName)
	if canonicalName == "" {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.tpl.Members {
		if s.tpl.Members[i].CanonicalName == canonicalName {
			idx = i
			break
		}
	}
	if idx < 0 || s.tpl.Members[idx].CropFile != "" {
		return
	}
	crop := extractBoxCrop(img, box, 2)
	if crop == nil {
		return
	}
	fileName := s.tpl.Members[idx].ID + ".png"
	if err := s.writeCropFile(fileName, crop); err != nil {
		return
	}
	s.tpl.Members[idx].CropFile = fileName
	s.tpl.Members[idx].UpdatedAt = time.Now()
	_ = s.saveLocked()
}

// LookupByNorm searches the template's canonical names and aliases for norm.
func (s *TemplateStore) LookupByNorm(norm string) (TemplateMember, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return lookupTemplateByNorm(s.tpl, norm)
}

func lookupTemplateByNorm(tpl RosterTemplate, norm string) (TemplateMember, bool) {
	if norm == "" {
		return TemplateMember{}, false
	}
	for _, m := range tpl.Members {
		if normalizeName(m.CanonicalName) == norm {
			return m, true
		}
	}
	for _, m := range tpl.Members {
		for _, al := range m.Aliases {
			if normalizeName(al) == norm {
				return m, true
			}
		}
	}
	return TemplateMember{}, false
}

// ExtractMemberCropFromBatch best-effort extracts the name crop image for a
// member from an existing capture batch sidecar.
func ExtractMemberCropFromBatch(name, batchID, dataPath string) image.Image {
	name = strings.TrimSpace(name)
	batchID = strings.TrimSpace(batchID)
	if name == "" || batchID == "" || dataPath == "" {
		return nil
	}
	cf, err := readCapture(captureFilePath(dataPath, batchID))
	if err != nil {
		return nil
	}
	var box [][]float64
	nameNorm := normalizeName(name)
	for _, row := range cf.Rows {
		if row.FinalName == name || row.CleanName == name || (nameNorm != "" && normalizeName(row.FinalName) == nameNorm) {
			if len(row.NameBox) >= 2 {
				box = row.NameBox
				break
			}
		}
	}
	if len(box) < 2 {
		return nil
	}
	f, err := os.Open(captureAssetPath(dataPath, batchID))
	if err != nil {
		return nil
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil
	}
	return extractBoxCrop(img, box, 2)
}

func memberIdentityKey(name string) string {
	n := normalizeName(name)
	if n != "" {
		return n
	}
	return strings.TrimSpace(name)
}

func dedupAliases(canonical string, aliases []string) []string {
	canonKey := memberIdentityKey(canonical)
	seen := make(map[string]bool, len(aliases))
	out := make([]string, 0, len(aliases))
	for _, a := range aliases {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		k := memberIdentityKey(a)
		if k == canonKey || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, a)
	}
	return out
}

// extractBoxCrop crops img to the axis-aligned bounding box of poly with pad px.
func extractBoxCrop(img image.Image, box [][]float64, pad int) image.Image {
	if img == nil || len(box) < 2 {
		return nil
	}
	minX, minY, maxX, maxY, ok := boxBoundsX(box)
	if !ok {
		return nil
	}
	rect := image.Rect(int(minX)-pad, int(minY)-pad, int(maxX)+pad+1, int(maxY)+pad+1)
	rect = rect.Intersect(img.Bounds())
	if rect.Dx() <= 0 || rect.Dy() <= 0 {
		return nil
	}
	sub, ok := img.(interface {
		SubImage(r image.Rectangle) image.Image
	})
	if ok {
		return sub.SubImage(rect)
	}
	dst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			dst.Set(x-rect.Min.X, y-rect.Min.Y, img.At(x, y))
		}
	}
	return dst
}

// glyphSignature represents a binarized, tight-cropped, 64x16 resampled glyph
// mask for fast normalized cross-correlation matching between name crops.
type glyphSignature struct {
	grid     [glyphSigW * glyphSigH]float64
	aspect   float64
	inkCount int
}

// buildGlyphSignature extracts a foreground ink mask using the same per-row
// adaptive threshold logic as internal/ocr/tencent.go so both dark rows and
// teal-highlighted rows normalize identically.
func buildGlyphSignature(img image.Image) (glyphSignature, bool) {
	if img == nil {
		return glyphSignature{}, false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 4 || h < 4 {
		return glyphSignature{}, false
	}

	mask := make([]bool, w*h)
	maxes := make([]int, w)
	lumas := make([]int, w)
	minInkX, minInkY := w, h
	maxInkX, maxInkY := -1, -1
	inkCount := 0

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			maxes[x], lumas[x] = glyphPixelLevels(img.At(b.Min.X+x, b.Min.Y+y))
		}
		chMin := 120
		if v := medianIntCopy(maxes) + 20; v > chMin {
			chMin = v
		}
		luMin := 60
		if v := medianIntCopy(lumas) + 12; v > luMin {
			luMin = v
		}
		for x := 0; x < w; x++ {
			if maxes[x] > chMin && lumas[x] > luMin {
				mask[y*w+x] = true
				inkCount++
				if x < minInkX {
					minInkX = x
				}
				if x > maxInkX {
					maxInkX = x
				}
				if y < minInkY {
					minInkY = y
				}
				if y > maxInkY {
					maxInkY = y
				}
			}
		}
	}

	if inkCount < 12 || maxInkX <= minInkX || maxInkY <= minInkY {
		return glyphSignature{}, false
	}

	tightW := maxInkX - minInkX + 1
	tightH := maxInkY - minInkY + 1
	if tightW < 3 || tightH < 3 {
		return glyphSignature{}, false
	}

	var sig glyphSignature
	sig.aspect = float64(tightW) / float64(tightH)
	sig.inkCount = inkCount

	for gy := 0; gy < glyphSigH; gy++ {
		fy := (float64(gy) + 0.5) * float64(tightH) / float64(glyphSigH)
		y0 := int(math.Floor(fy - 0.5))
		y1 := y0 + 1
		wy := (fy - 0.5) - float64(y0)
		if y0 < 0 {
			y0, wy = 0, 0
		}
		if y1 >= tightH {
			y1 = tightH - 1
		}
		for gx := 0; gx < glyphSigW; gx++ {
			fx := (float64(gx) + 0.5) * float64(tightW) / float64(glyphSigW)
			x0 := int(math.Floor(fx - 0.5))
			x1 := x0 + 1
			wx := (fx - 0.5) - float64(x0)
			if x0 < 0 {
				x0, wx = 0, 0
			}
			if x1 >= tightW {
				x1 = tightW - 1
			}
			v00 := boolToFloat(mask[(minInkY+y0)*w+(minInkX+x0)])
			v10 := boolToFloat(mask[(minInkY+y0)*w+(minInkX+x1)])
			v01 := boolToFloat(mask[(minInkY+y1)*w+(minInkX+x0)])
			v11 := boolToFloat(mask[(minInkY+y1)*w+(minInkX+x1)])
			top := v00*(1-wx) + v10*wx
			bot := v01*(1-wx) + v11*wx
			sig.grid[gy*glyphSigW+gx] = top*(1-wy) + bot*wy
		}
	}
	return sig, true
}

func boolToFloat(v bool) float64 {
	if v {
		return 1
	}
	return 0
}

func glyphPixelLevels(c color.Color) (maxChannel, luma int) {
	r, g, b, _ := c.RGBA()
	r8, g8, b8 := int(r>>8), int(g>>8), int(b>>8)
	maxChannel = r8
	if g8 > maxChannel {
		maxChannel = g8
	}
	if b8 > maxChannel {
		maxChannel = b8
	}
	return maxChannel, (299*r8 + 587*g8 + 114*b8) / 1000
}

func medianIntCopy(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	cp := append([]int(nil), xs...)
	sort.Ints(cp)
	return cp[len(cp)/2]
}

// scoreGlyphSignatures computes the best zero-mean normalized cross-correlation
// across small shifts dx in [-2, 2], dy in [-1, 1].
func scoreGlyphSignatures(a, b glyphSignature) float64 {
	maxAsp := math.Max(a.aspect, b.aspect)
	if maxAsp <= 0 || math.Abs(a.aspect-b.aspect)/maxAsp > visualAspectMaxDiff {
		return 0
	}

	best := 0.0
	for dy := -1; dy <= 1; dy++ {
		for dx := -2; dx <= 2; dx++ {
			score := shiftNCC(&a.grid, &b.grid, dx, dy)
			if score > best {
				best = score
			}
		}
	}
	return best
}

func shiftNCC(a, b *[glyphSigW * glyphSigH]float64, dx, dy int) float64 {
	const n = glyphSigW * glyphSigH
	var sumA, sumB float64
	for y := 0; y < glyphSigH; y++ {
		by := y + dy
		for x := 0; x < glyphSigW; x++ {
			sumA += a[y*glyphSigW+x]
			bx := x + dx
			if bx >= 0 && bx < glyphSigW && by >= 0 && by < glyphSigH {
				sumB += b[by*glyphSigW+bx]
			}
		}
	}
	meanA := sumA / float64(n)
	meanB := sumB / float64(n)

	var num, denA, denB float64
	for y := 0; y < glyphSigH; y++ {
		by := y + dy
		for x := 0; x < glyphSigW; x++ {
			da := a[y*glyphSigW+x] - meanA
			vb := 0.0
			bx := x + dx
			if bx >= 0 && bx < glyphSigW && by >= 0 && by < glyphSigH {
				vb = b[by*glyphSigW+bx]
			}
			db := vb - meanB
			num += da * db
			denA += da * da
			denB += db * db
		}
	}
	if denA < 1e-9 || denB < 1e-9 {
		return 0
	}
	return num / math.Sqrt(denA*denB)
}

// LoadGlyphSignatures reads all saved member crop PNGs and computes their
// visual signatures keyed by CanonicalName.
func (s *TemplateStore) LoadGlyphSignatures() map[string]glyphSignature {
	tpl := s.Get()
	out := make(map[string]glyphSignature, len(tpl.Members))
	for _, m := range tpl.Members {
		if m.CropFile == "" {
			continue
		}
		path := filepath.Join(s.cropsDir, m.CropFile)
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		img, _, decErr := image.Decode(f)
		_ = f.Close()
		if decErr != nil {
			continue
		}
		if sig, ok := buildGlyphSignature(img); ok {
			out[m.CanonicalName] = sig
		}
	}
	return out
}

// matchVisualSignature finds the best unused template member whose glyph
// signature exceeds both the absolute floor and the second-best margin.
func matchVisualSignature(sig glyphSignature, sigs map[string]glyphSignature, used map[string]bool) (string, float64) {
	if len(sigs) == 0 {
		return "", 0
	}
	bestName := ""
	bestScore := 0.0
	secondScore := 0.0

	names := make([]string, 0, len(sigs))
	for name := range sigs {
		if !used[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	for _, name := range names {
		score := scoreGlyphSignatures(sig, sigs[name])
		if score > bestScore {
			secondScore = bestScore
			bestScore = score
			bestName = name
		} else if score > secondScore {
			secondScore = score
		}
	}
	if bestName == "" || bestScore < visualMatchMinScore {
		return "", 0
	}
	if secondScore > 0 && (bestScore-secondScore) < visualMatchMinMargin {
		return "", 0
	}
	return bestName, bestScore
}
