package profile

import (
	"archive/tar"
	"bytes"
	"os"
	"strings"
	"testing"

	profileapi "github.com/awrenn/vm/pkg/profile"
)

func TestExtractBuildContextVerifiesDigestAndModes(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(source+"/Image.pkr.hcl", []byte("packer {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	digest, err := profileapi.DigestBuildContext(os.DirFS(source), ".")
	if err != nil {
		t.Fatal(err)
	}
	archive := buildContextArchive(t, []tar.Header{{Name: "Image.pkr.hcl", Typeflag: tar.TypeReg, Mode: 0o644, Size: 10}}, [][]byte{[]byte("packer {}\n")})
	destination := t.TempDir() + "/build"
	if err := ExtractBuildContext(bytes.NewReader(archive), destination, digest); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(destination + "/Image.pkr.hcl")
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("entrypoint mode = %v, %v", info.Mode().Perm(), err)
	}
}

func TestExtractBuildContextRejectsHostileEntries(t *testing.T) {
	for name, header := range map[string]tar.Header{
		"traversal": {Name: "../escape", Typeflag: tar.TypeReg},
		"symlink":   {Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/tmp/target"},
		"absolute":  {Name: "/escape", Typeflag: tar.TypeReg},
	} {
		t.Run(name, func(t *testing.T) {
			archive := buildContextArchive(t, []tar.Header{header}, [][]byte{nil})
			if err := ExtractBuildContext(bytes.NewReader(archive), t.TempDir()+"/build", "sha256:missing"); err == nil {
				t.Fatal("ExtractBuildContext succeeded")
			}
		})
	}
	archive := append(buildContextArchive(t, []tar.Header{{Name: "Image.pkr.hcl", Typeflag: tar.TypeReg}}, [][]byte{nil}), []byte("not-zero")...)
	if err := ExtractBuildContext(bytes.NewReader(archive), t.TempDir()+"/build", "sha256:missing"); err == nil || !strings.Contains(err.Error(), "trailing") {
		t.Fatalf("trailing data error = %v", err)
	}
}

func buildContextArchive(t *testing.T, headers []tar.Header, data [][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	for index := range headers {
		header := headers[index]
		header.Size = int64(len(data[index]))
		if err := writer.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(data[index]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
