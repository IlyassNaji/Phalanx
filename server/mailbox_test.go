package server

import (
	"strings"
	"testing"
)

func TestValidateMailboxConfig(t *testing.T) {
	good := mailboxConfig{Host: "imap.example.com", Port: 993, Username: "researcher@example.com", Password: "app-password"}
	if err := validateMailboxConfig(good); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	for _, bad := range []mailboxConfig{
		{Host: "https://imap.example.com", Port: 993, Username: good.Username, Password: good.Password},
		{Host: good.Host, Port: 0, Username: good.Username, Password: good.Password},
		{Host: good.Host, Port: 993, Username: good.Username},
	} {
		if err := validateMailboxConfig(bad); err == nil {
			t.Errorf("accepted invalid config: %+v", bad)
		}
	}
}

func TestMailboxTextAndLinks(t *testing.T) {
	raw := strings.Join([]string{
		"From: sender@example.com",
		"Content-Type: multipart/alternative; boundary=parts",
		"",
		"--parts",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		"Confirm here: https://example.com/verify?token=3Dabc",
		"--parts",
		"Content-Type: text/html",
		"",
		"<a href=\"https://example.com/other\">Other</a>",
		"--parts--",
		"",
	}, "\r\n")
	got := mailboxText([]byte(raw))
	if !strings.Contains(got, "token=abc") || strings.Contains(got, "<a") {
		t.Fatalf("unexpected decoded message: %q", got)
	}
	links := mailboxLinks(got)
	if len(links) != 1 || links[0] != "https://example.com/verify?token=abc" {
		t.Fatalf("links = %v", links)
	}

	htmlOnly := "Content-Type: text/html\r\n\r\n<script>ignored()</script><a href=\"https://example.com/activate\">Activate</a>"
	got = mailboxText([]byte(htmlOnly))
	if strings.Contains(got, "ignored") || !strings.Contains(got, "https://example.com/activate") {
		t.Fatalf("unexpected HTML preview: %q", got)
	}
}
