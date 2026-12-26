// Photos and screenshots: read once by the AI and turned into text, which then goes the same way as
// a typed message. Limits keep the cost down.
package telegram

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	_ "image/png" // screenshots sent as files
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/ai"
)

const (
	maxImages         = 3  // per message or album
	staffImageLimit   = 20 // per day
	contactImageLimit = 5  // per day
	maxImageSide      = 1280
	maxImageBytes     = 5 << 20
	pictureTTL        = 15 * time.Minute
)

// picture is a description waiting for the words that say what to do with it.
type picture struct {
	text    string
	images  []ai.Image
	expires time.Time
}

// groupAlbums joins the pictures of one album, which arrive as separate messages.
func groupAlbums(ups []Update) []Update {
	first := map[string]*Message{}
	for _, u := range ups {
		m := u.Message
		if m == nil || m.MediaGroupID == "" {
			continue
		}
		head := first[m.MediaGroupID]
		if head == nil {
			first[m.MediaGroupID] = m
			continue
		}
		head.Album = append(head.Album, m)
		if head.Caption == "" {
			head.Caption = m.Caption
		}
		m.From = nil // handled together with the first one
	}
	return ups
}

func isImageFile(a *Attachment) bool {
	return a != nil && (a.MimeType == "image/png" || a.MimeType == "image/jpeg")
}

// fileOf returns the file to read for one message: the largest photo size that fits the limit.
func fileOf(m *Message) string {
	if isImageFile(m.Document) && m.Document.FileSize <= maxImageBytes {
		return m.Document.FileID
	}
	best, side := "", 0
	for _, p := range m.Photo {
		if s := max(p.Width, p.Height); best == "" || (s <= maxImageSide && s > side) {
			best, side = p.FileID, s
		}
	}
	return best
}

// shrink re-encodes a picture that is larger than the limit (screenshots sent as files).
func shrink(data []byte) (ai.Image, bool) {
	kind := http.DetectContentType(data)
	if kind != "image/jpeg" && kind != "image/png" {
		return ai.Image{}, false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width*cfg.Height > 40_000_000 {
		return ai.Image{}, false
	}
	side := max(cfg.Width, cfg.Height)
	if side <= maxImageSide {
		return ai.Image{MediaType: kind, Data: data}, true
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return ai.Image{}, false
	}
	b := src.Bounds()
	w, h := max(1, b.Dx()*maxImageSide/side), max(1, b.Dy()*maxImageSide/side)
	dst := image.NewRGBA64(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			// Average the source block, so small text stays readable.
			x0, y0 := b.Min.X+x*b.Dx()/w, b.Min.Y+y*b.Dy()/h
			x1, y1 := b.Min.X+(x+1)*b.Dx()/w, b.Min.Y+(y+1)*b.Dy()/h
			var r, g, bl, a, n uint64
			for sy := y0; sy < max(y1, y0+1); sy++ {
				for sx := x0; sx < max(x1, x0+1); sx++ {
					cr, cg, cb, ca := src.At(sx, sy).RGBA()
					r, g, bl, a, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca), n+1
				}
			}
			i := dst.PixOffset(x, y)
			for k, v := range [4]uint64{r / n, g / n, bl / n, a / n} {
				dst.Pix[i+2*k], dst.Pix[i+2*k+1] = byte(v>>8), byte(v)
			}
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85}); err != nil {
		return ai.Image{}, false
	}
	return ai.Image{MediaType: "image/jpeg", Data: out.Bytes()}, true
}

// takeImageQuota reserves up to n pictures of the sender's daily limit and returns how many fit.
func (b *Bot) takeImageQuota(tgID int64, n, limit int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := "img:" + strconv.FormatInt(tgID, 10) + time.Now().Format(":2006-01-02")
	n = max(0, min(n, limit-b.contactAI[key]))
	b.contactAI[key] += n
	return n
}

// readMedia turns the attachments of a message into the text to process. handled=true means the
// message needs nothing more. It is called only for staff and known customer contacts, so strangers
// never cost anything.
func (b *Bot) readMedia(ctx context.Context, m *Message, userID *uuid.UUID, text string) (string, bool, error) {
	chat, tgID := m.Chat.ID, m.From.ID
	delete(b.shots, tgID) // updates are handled one at a time
	all := append([]*Message{m}, m.Album...)
	var files []string
	for _, x := range all {
		if id := fileOf(x); id != "" {
			files = append(files, id)
		}
	}
	caption := strings.TrimSpace(m.Caption)
	if len(files) == 0 {
		if m.Video != nil || m.VideoNote != nil || m.Voice != nil || (m.Document != nil && m.Document.FileSize > 0 && strings.HasPrefix(m.Document.MimeType, "video/")) {
			return "", true, b.send(ctx, chat, "Видео и голосовые я не принимаю. Пришлите скриншот момента с ошибкой и напишите словами, что случилось.", nil)
		}
		// A description sent earlier belongs to this message.
		b.mu.Lock()
		p, ok := b.pictures[tgID]
		if ok && text != "" && !strings.HasPrefix(text, "/") {
			delete(b.pictures, tgID)
		}
		b.mu.Unlock()
		if ok && text != "" && !strings.HasPrefix(text, "/") && time.Now().Before(p.expires) {
			b.shots[tgID] = p.images
			return text + "\n\n" + p.text, false, nil
		}
		return text, false, nil
	}
	if b.d.Intake == nil {
		return text, false, nil
	}
	limit := contactImageLimit
	if userID != nil {
		limit = staffImageLimit
	}
	want := min(len(files), maxImages)
	got := b.takeImageQuota(tgID, want, limit)
	if got == 0 {
		return "", true, b.send(ctx, chat, "Дневной лимит картинок исчерпан. Опишите проблему словами.", nil)
	}
	if got < len(files) {
		_ = b.send(ctx, chat, "Посмотрю только "+strconv.Itoa(got)+" из "+strconv.Itoa(len(files))+" картинок (лимит).", nil)
	}
	var images []ai.Image
	for _, id := range files[:got] {
		data, err := b.client.Download(ctx, id, maxImageBytes)
		if err != nil {
			b.d.Log.Warn("telegram: download picture", "err", err)
			continue
		}
		if img, ok := shrink(data); ok {
			images = append(images, img)
		}
	}
	if len(images) == 0 {
		return "", true, b.send(ctx, chat, "Не смог открыть картинку. Пришлите её как фото.", nil)
	}
	description, err := b.d.Intake.Describe(ctx, caption, images, userID)
	if err != nil || description == "" {
		b.d.Log.Warn("telegram: describe picture", "err", err)
		return "", true, b.send(ctx, chat, "Не смог посмотреть картинку: AI недоступен или исчерпан лимит расходов. Опишите проблему словами.", nil)
	}
	described := "На скриншоте: " + description
	if caption == "" && userID != nil && repliedKey(m) != "" { // a screenshot sent in reply to a task
		b.shots[tgID] = images
		return described, false, nil
	}
	if caption != "" {
		b.shots[tgID] = images
		return caption + "\n\n" + described, false, nil
	}
	b.mu.Lock()
	drafting := b.drafts[tgID] != nil && b.drafts[tgID].Asking
	if !drafting {
		b.pictures[tgID] = picture{text: described, images: images, expires: time.Now().Add(pictureTTL)}
	}
	b.mu.Unlock()
	if drafting { // the picture is the answer to the open questions
		b.shots[tgID] = images
		return described, false, nil
	}
	return "", true, b.send(ctx, chat, fit(described+"\n\nЧто с этим сделать? Напишите одним сообщением."), nil)
}

// keepPictures stores the screenshots of the draft with the task made from it.
func (b *Bot) keepPictures(ctx context.Context, taskID uuid.UUID, d *draft) {
	if b.d.TaskImages == nil {
		return
	}
	for _, img := range d.Images {
		if err := b.d.TaskImages.Add(ctx, taskID, img.MediaType, img.Data); err != nil {
			b.d.Log.Warn("telegram: keep picture", "task", taskID, "err", err)
		}
	}
}
