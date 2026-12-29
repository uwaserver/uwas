package proxy

import (
	"bufio"
	"io"
	"strings"
	"testing"
)

func TestUpgradeSkipsInterimResponses(t *testing.T) {
	const hints = "HTTP/1.1 103 Early Hints\r\nLink: </app.css>\r\n\r\n"
	const switching = "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n"
	r := bufio.NewReader(strings.NewReader(hints + switching + "frame"))
	head, status, err := readUpgradeResponseHead(r)
	if err != nil || status != 101 || string(head) != switching {
		t.Fatalf("expected switching protocols, got %d %q, %v", status, head, err)
	}
	if rest, err := io.ReadAll(r); err != nil || string(rest) != "frame" {
		t.Fatalf("remaining stream = %q, %v", rest, err)
	}
}
