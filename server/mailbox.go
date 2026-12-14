package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/IlyassNaji/phalanx/db"
	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"golang.org/x/net/html"
)

const (
	mailboxSettingKey = "imap.config"
	mailboxLimit      = 30
	mailboxBodyLimit  = 64 << 10
)

type mailboxConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type mailboxMessage struct {
	UID     uint32    `json:"uid"`
	From    string    `json:"from"`
	Subject string    `json:"subject"`
	Date    time.Time `json:"date"`
	Size    uint32    `json:"size"`
}

func readMailboxConfig(pg *db.DB) (mailboxConfig, bool, error) {
	raw, ok, err := pg.GetSetting(mailboxSettingKey)
	if err != nil || !ok || raw == "" {
		return mailboxConfig{}, false, err
	}
	var cfg mailboxConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return mailboxConfig{}, false, err
	}
	return cfg, true, nil
}

func validateMailboxConfig(cfg mailboxConfig) error {
	cfg.Host = strings.TrimSpace(cfg.Host)
	if cfg.Host == "" || len(cfg.Host) > 253 || strings.ContainsAny(cfg.Host, " \t\r\n/:@\\") {
		return errors.New("enter a valid IMAP host without a scheme or port")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return errors.New("IMAP port must be between 1 and 65535")
	}
	if strings.TrimSpace(cfg.Username) == "" || len(cfg.Username) > 320 {
		return errors.New("enter an IMAP username")
	}
	if cfg.Password == "" || len(cfg.Password) > 4096 {
		return errors.New("enter an IMAP password or app password")
	}
	return nil
}

func (s *Server) mailboxConfigGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	pg := s.pg(w)
	if pg == nil {
		return
	}
	cfg, configured, err := readMailboxConfig(pg)
	if err != nil {
		writeErr(w, 500, "mailbox settings unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{
		"configured": configured, "host": cfg.Host, "port": cfg.Port,
		"username": cfg.Username, "has_password": cfg.Password != "",
	})
}

func (s *Server) mailboxConfigPut(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	pg := s.pg(w)
	if pg == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var req mailboxConfig
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeErr(w, 400, "invalid mailbox settings")
		return
	}
	if req.Port == 0 {
		req.Port = 993
	}
	if req.Password == "" {
		old, configured, err := readMailboxConfig(pg)
		if err != nil {
			writeErr(w, 500, "mailbox settings unavailable")
			return
		}
		if configured && strings.EqualFold(strings.TrimSpace(req.Host), old.Host) && strings.TrimSpace(req.Username) == old.Username {
			req.Password = old.Password
		}
	}
	req.Host, req.Username = strings.TrimSpace(req.Host), strings.TrimSpace(req.Username)
	if err := validateMailboxConfig(req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	raw, err := json.Marshal(req)
	if err != nil || pg.SetSetting(mailboxSettingKey, string(raw)) != nil {
		writeErr(w, 500, "could not save mailbox settings")
		return
	}
	s.mailboxConfigGet(w, r)
}

func (s *Server) mailboxConfigDelete(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	pg := s.pg(w)
	if pg == nil {
		return
	}
	if err := pg.SetSetting(mailboxSettingKey, ""); err != nil {
		writeErr(w, 500, "could not remove mailbox settings")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// dialMailbox uses implicit TLS only. The connection deadline bounds the entire
// login/search/fetch operation, and request cancellation closes the socket.
func dialMailbox(ctx context.Context, cfg mailboxConfig) (*client.Client, error) {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	raw, err := (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, errors.New("could not connect to the IMAP host")
	}
	secure := tls.Client(raw, &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12})
	if err := secure.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		secure.Close()
		return nil, errors.New("could not set IMAP timeout")
	}
	stop := context.AfterFunc(ctx, func() { _ = secure.Close() })
	if err := secure.HandshakeContext(ctx); err != nil {
		stop()
		secure.Close()
		return nil, errors.New("IMAP TLS handshake failed; check the host and certificate")
	}
	c, err := client.New(secure)
	if err != nil {
		stop()
		secure.Close()
		return nil, errors.New("IMAP server greeting failed")
	}
	// Closing the request context terminates the socket; Terminate in each
	// handler closes it after the operation finishes.
	if err := c.Login(cfg.Username, cfg.Password); err != nil {
		stop()
		c.Terminate()
		return nil, errors.New("IMAP login failed; check the username and app password")
	}
	return c, nil
}

func (s *Server) mailboxConnection(w http.ResponseWriter, r *http.Request) *client.Client {
	w.Header().Set("Cache-Control", "no-store")
	pg := s.pg(w)
	if pg == nil {
		return nil
	}
	cfg, configured, err := readMailboxConfig(pg)
	if err != nil {
		writeErr(w, 500, "mailbox settings unavailable")
		return nil
	}
	if !configured {
		writeErr(w, 409, "configure the mailbox first")
		return nil
	}
	c, err := dialMailbox(r.Context(), cfg)
	if err != nil {
		writeErr(w, 502, err.Error())
		return nil
	}
	return c
}

func (s *Server) mailboxTest(w http.ResponseWriter, r *http.Request) {
	c := s.mailboxConnection(w, r)
	if c == nil {
		return
	}
	defer c.Terminate()
	box, err := c.Select("INBOX", true)
	if err != nil {
		writeErr(w, 502, "could not open the INBOX folder")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "messages": box.Messages})
}

func mailboxFrom(addrs []*imap.Address) string {
	if len(addrs) == 0 || addrs[0] == nil {
		return ""
	}
	a := addrs[0]
	if a.PersonalName != "" {
		return a.PersonalName + " <" + a.Address() + ">"
	}
	return a.Address()
}

func mailboxMetadata(msg *imap.Message) mailboxMessage {
	out := mailboxMessage{UID: msg.Uid, Size: msg.Size}
	if msg.Envelope != nil {
		out.From = mailboxFrom(msg.Envelope.From)
		out.Subject = msg.Envelope.Subject
		out.Date = msg.Envelope.Date
	}
	return out
}

func fetchMailboxMessages(c *client.Client, uids []uint32, items []imap.FetchItem) ([]*imap.Message, error) {
	set := new(imap.SeqSet)
	for _, uid := range uids {
		set.AddNum(uid)
	}
	messages := make(chan *imap.Message, len(uids))
	done := make(chan error, 1)
	go func() { done <- c.UidFetch(set, items, messages) }()
	out := make([]*imap.Message, 0, len(uids))
	for msg := range messages {
		if msg != nil {
			out = append(out, msg)
		}
	}
	return out, <-done
}

func (s *Server) mailboxMessages(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(query) > 100 {
		writeErr(w, 400, "search text is too long")
		return
	}
	c := s.mailboxConnection(w, r)
	if c == nil {
		return
	}
	defer c.Terminate()
	if _, err := c.Select("INBOX", true); err != nil {
		writeErr(w, 502, "could not open the INBOX folder")
		return
	}
	criteria := imap.NewSearchCriteria()
	criteria.Since = time.Now().AddDate(0, 0, -30)
	if query != "" {
		criteria.Text = []string{query}
	}
	uids, err := c.UidSearch(criteria)
	if err != nil {
		writeErr(w, 502, "IMAP search failed")
		return
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	if len(uids) > mailboxLimit {
		uids = uids[len(uids)-mailboxLimit:]
	}
	if len(uids) == 0 {
		writeJSON(w, 200, map[string]any{"messages": []mailboxMessage{}})
		return
	}
	msgs, err := fetchMailboxMessages(c, uids, []imap.FetchItem{imap.FetchUid, imap.FetchEnvelope, imap.FetchRFC822Size})
	if err != nil {
		writeErr(w, 502, "IMAP message retrieval failed")
		return
	}
	out := make([]mailboxMessage, 0, len(msgs))
	for _, msg := range msgs {
		out = append(out, mailboxMetadata(msg))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID > out[j].UID })
	writeJSON(w, 200, map[string]any{"messages": out})
}

func (s *Server) mailboxMessageGet(w http.ResponseWriter, r *http.Request) {
	uid64, err := strconv.ParseUint(r.PathValue("uid"), 10, 32)
	if err != nil || uid64 == 0 {
		writeErr(w, 400, "invalid message UID")
		return
	}
	c := s.mailboxConnection(w, r)
	if c == nil {
		return
	}
	defer c.Terminate()
	if _, err := c.Select("INBOX", true); err != nil {
		writeErr(w, 502, "could not open the INBOX folder")
		return
	}
	section := &imap.BodySectionName{Peek: true, Partial: []int{0, mailboxBodyLimit}}
	msgs, err := fetchMailboxMessages(c, []uint32{uint32(uid64)}, []imap.FetchItem{imap.FetchUid, imap.FetchEnvelope, imap.FetchRFC822Size, section.FetchItem()})
	if err != nil {
		writeErr(w, 502, "IMAP message retrieval failed")
		return
	}
	if len(msgs) == 0 {
		writeErr(w, 404, "message not found")
		return
	}
	body := msgs[0].GetBody(section)
	if body == nil {
		writeErr(w, 502, "IMAP server did not return a message body")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(body, mailboxBodyLimit))
	if err != nil {
		writeErr(w, 502, "could not read message body")
		return
	}
	text := mailboxText(raw)
	writeJSON(w, 200, map[string]any{
		"message":   mailboxMetadata(msgs[0]),
		"body_text": text,
		"links":     mailboxLinks(text),
		"truncated": msgs[0].Size > mailboxBodyLimit,
	})
}

// mailboxText renders text without returning HTML markup to the UI. Attachments
// are ignored; transfer encodings are decoded for common verification emails.
func mailboxText(raw []byte) string {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return strings.TrimSpace(string(raw))
	}
	return strings.TrimSpace(mailboxPart(msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"), msg.Body, 0))
}

func mailboxPart(contentType, transfer string, body io.Reader, depth int) string {
	if depth > 3 {
		return ""
	}
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType == "" {
		mediaType = "text/plain"
	}
	if strings.HasPrefix(mediaType, "multipart/") {
		reader := multipart.NewReader(body, params["boundary"])
		fallback := ""
		for i := 0; i < 20; i++ {
			part, err := reader.NextPart()
			if err != nil {
				break
			}
			if strings.HasPrefix(strings.ToLower(part.Header.Get("Content-Disposition")), "attachment") {
				part.Close()
				continue
			}
			text := mailboxPart(part.Header.Get("Content-Type"), part.Header.Get("Content-Transfer-Encoding"), part, depth+1)
			part.Close()
			if text == "" {
				continue
			}
			partType, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
			if partType == "text/plain" {
				return text
			}
			if fallback == "" {
				fallback = text
			}
		}
		return fallback
	}
	var decoded io.Reader = body
	switch strings.ToLower(strings.TrimSpace(transfer)) {
	case "base64":
		decoded = base64.NewDecoder(base64.StdEncoding, body)
	case "quoted-printable":
		decoded = quotedprintable.NewReader(body)
	}
	data, _ := io.ReadAll(io.LimitReader(decoded, mailboxBodyLimit))
	if mediaType == "text/html" {
		return mailboxHTMLText(data)
	}
	if mediaType != "text/plain" {
		return ""
	}
	return string(data)
}

func mailboxHTMLText(data []byte) string {
	z := html.NewTokenizer(bytes.NewReader(data))
	var out strings.Builder
	skip := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.Join(strings.Fields(out.String()), " ")
		case html.StartTagToken:
			name, more := z.TagName()
			if string(name) == "script" || string(name) == "style" {
				skip++
			}
			if string(name) == "a" && skip == 0 {
				for more {
					key, value, next := z.TagAttr()
					if string(key) == "href" && (strings.HasPrefix(string(value), "https://") || strings.HasPrefix(string(value), "http://")) {
						out.Write(value)
						out.WriteByte(' ')
					}
					more = next
				}
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			if (string(name) == "script" || string(name) == "style") && skip > 0 {
				skip--
			}
		case html.TextToken:
			if skip == 0 {
				out.Write(z.Text())
				out.WriteByte(' ')
			}
		}
	}
}

var mailboxURL = regexp.MustCompile(`https?://[^\s<>"']+`)

func mailboxLinks(text string) []string {
	matches := mailboxURL.FindAllString(text, 10)
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		link := strings.TrimRight(match, ".,;)")
		if link != "" && !seen[link] {
			out = append(out, link)
			seen[link] = true
		}
	}
	return out
}
