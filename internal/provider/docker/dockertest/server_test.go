package dockertest

import (
	"os"
	"path/filepath"
	"testing"
)

// Close followed at once by Listen ("daemon gone" and "daemon back") must
// leave the socket in place: the old accept loop, which may only now get to
// run, must not unlink the path of the new listener.
func TestListenAfterCloseKeepsTheSocket(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for i := 0; i < 300; i++ {
		s.Close()
		if _, err := os.Stat(s.Socket()); !os.IsNotExist(err) {
			t.Fatalf("round %d: the socket outlived Close: %v", i, err)
		}
		if err := s.Listen(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(s.Socket()); err != nil {
			t.Fatalf("round %d: the socket is gone after Listen: %v", i, err)
		}
	}
}
