package docker

import "testing"

// Демультиплексор логов Docker: 8-байтовые заголовки снимаются (IQD-SEC-012).
func TestDemux(t *testing.T) {
	// два потока: stdout "hello\n" (1), stderr "err\n" (2)
	raw := []byte{1, 0, 0, 0, 0, 0, 0, 6, 'h', 'e', 'l', 'l', 'o', '\n',
		2, 0, 0, 0, 0, 0, 0, 4, 'e', 'r', 'r', '\n'}
	if got := string(Demux(raw)); got != "hello\nerr\n" {
		t.Fatalf("demux=%q", got)
	}
	if got := string(Demux([]byte("plain text"))); got != "plain text" {
		t.Fatalf("plain=%q", got)
	}
}
