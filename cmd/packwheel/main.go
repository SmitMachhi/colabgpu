// Command packwheel wraps a compiled colabgpu binary into a PEP 427 PyPI wheel.
package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/base64"
	"flag"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var wheelTime = time.Unix(1700000000, 0).UTC()

func main() {
	binPath := flag.String("bin", "", "Path to compiled colabgpu binary")
	verFlag := flag.String("ver", "", "Package version (e.g. v0.2.0)")
	goos := flag.String("goos", "", "Target GOOS")
	goarch := flag.String("goarch", "", "Target GOARCH")
	readmePath := flag.String("readme", "", "Optional README.md path")
	outDir := flag.String("out", "dist", "Output directory")
	flag.Parse()

	if *binPath == "" || *goos == "" || *goarch == "" {
		fmt.Fprintln(os.Stderr, "packwheel: -bin, -goos, and -goarch are required")
		os.Exit(2)
	}
	whl, err := packWheel(*binPath, *verFlag, *goos, *goarch, *readmePath, *outDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "packwheel: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(whl)
}

func normalizeVersion(raw string) string {
	v := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "v"))
	if v == "" || v == "dev" {
		return "0.0.0.dev0"
	}
	return strings.ReplaceAll(v, "-", ".")
}

func platformInfo(goos, goarch string) (string, string, error) {
	switch goos + "/" + goarch {
	case "windows/amd64":
		return "win_amd64", "colabgpu.exe", nil
	case "windows/arm64":
		return "win_arm64", "colabgpu.exe", nil
	case "darwin/arm64":
		return "macosx_11_0_arm64", "colabgpu", nil
	case "darwin/amd64":
		return "macosx_10_15_x86_64", "colabgpu", nil
	case "linux/amd64":
		return "manylinux_2_17_x86_64.manylinux2014_x86_64.musllinux_1_1_x86_64", "colabgpu", nil
	case "linux/arm64":
		return "manylinux_2_17_aarch64.manylinux2014_aarch64.musllinux_1_1_aarch64", "colabgpu", nil
	default:
		return "", "", fmt.Errorf("unsupported target %s/%s", goos, goarch)
	}
}

func packWheel(binPath, rawVer, goos, goarch, readmePath, outDir string) (string, error) {
	ver := normalizeVersion(rawVer)
	platTag, binName, err := platformInfo(goos, goarch)
	if err != nil {
		return "", err
	}
	binData, err := os.ReadFile(binPath)
	if err != nil {
		return "", fmt.Errorf("read binary: %w", err)
	}
	var readmeData []byte
	if readmePath != "" {
		if readmeData, err = os.ReadFile(readmePath); err != nil {
			return "", fmt.Errorf("read readme: %w", err)
		}
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return "", fmt.Errorf("create output dir: %w", err)
	}
	whlPath := filepath.Join(outDir, fmt.Sprintf("colabgpu-%s-py3-none-%s.whl", ver, platTag))
	return writeWheelFile(whlPath, ver, platTag, binName, binData, readmeData)
}

func writeWheelFile(whlPath, ver, platTag, binName string, binData, readmeData []byte) (string, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	var records []string
	dataPrefix := fmt.Sprintf("colabgpu-%s.data/scripts/", ver)
	distPrefix := fmt.Sprintf("colabgpu-%s.dist-info/", ver)

	if err := writeEntry(zw, &records, dataPrefix+binName, binData, 0o755); err != nil {
		return "", err
	}
	if err := writeEntry(zw, &records, distPrefix+"METADATA", buildMetadata(ver, readmeData), 0o644); err != nil {
		return "", err
	}
	if err := writeEntry(zw, &records, distPrefix+"WHEEL", buildWheelMeta(platTag), 0o644); err != nil {
		return "", err
	}
	recPath := distPrefix + "RECORD"
	records = append(records, recPath+",,")
	if err := writeEntry(zw, nil, recPath, []byte(strings.Join(records, "\n")+"\n"), 0o644); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	if err := os.WriteFile(whlPath, buf.Bytes(), 0644); err != nil {
		return "", err
	}
	return whlPath, nil
}

func buildMetadata(ver string, readme []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "Metadata-Version: 2.1\nName: colabgpu\nVersion: %s\n", ver)
	fmt.Fprintln(&b, "Summary: Run Hugging Face models, RL jobs, and fine-tuning scripts on the RTX PRO 6000, H100, and A100 GPUs in your Google AI subscription.")
	fmt.Fprintln(&b, "Home-page: https://github.com/SmitMachhi/colabgpu")
	fmt.Fprintln(&b, "License: MIT")
	fmt.Fprintln(&b, "Project-URL: Source, https://github.com/SmitMachhi/colabgpu")
	fmt.Fprintln(&b, "Project-URL: Releases, https://github.com/SmitMachhi/colabgpu/releases")
	fmt.Fprintln(&b, "Description-Content-Type: text/markdown")
	b.WriteByte('\n')
	if len(readme) > 0 {
		b.Write(readme)
	}
	return b.Bytes()
}

func buildWheelMeta(platTag string) []byte {
	var b bytes.Buffer
	fmt.Fprintln(&b, "Wheel-Version: 1.0")
	fmt.Fprintln(&b, "Generator: colabgpu-packwheel")
	fmt.Fprintln(&b, "Root-Is-Purelib: false")
	for _, t := range strings.Split(platTag, ".") {
		fmt.Fprintf(&b, "Tag: py3-none-%s\n", t)
	}
	return b.Bytes()
}

func compressDeflate(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	fw, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		return nil, fmt.Errorf("create deflate writer: %w", err)
	}
	if _, err := fw.Write(data); err != nil {
		return nil, fmt.Errorf("deflate write: %w", err)
	}
	if err := fw.Close(); err != nil {
		return nil, fmt.Errorf("deflate close: %w", err)
	}
	return buf.Bytes(), nil
}

func writeEntry(zw *zip.Writer, records *[]string, name string, data []byte, mode os.FileMode) error {
	comp, err := compressDeflate(data)
	if err != nil {
		return fmt.Errorf("compress zip entry %s: %w", name, err)
	}
	hdr := &zip.FileHeader{
		Name:               name,
		Method:             zip.Deflate,
		CreatorVersion:     20,
		ReaderVersion:      20,
		CRC32:              crc32.ChecksumIEEE(data),
		CompressedSize64:   uint64(len(comp)),
		UncompressedSize64: uint64(len(data)),
	}
	hdr.SetModTime(wheelTime)
	hdr.SetMode(mode)
	// Use CreateRaw with pre-compressed sizes so archive/zip omits streaming data descriptors rejected by PyPI.
	w, err := zw.CreateRaw(hdr)
	if err != nil {
		return fmt.Errorf("create zip entry %s: %w", name, err)
	}
	if _, err := w.Write(comp); err != nil {
		return fmt.Errorf("write zip entry %s: %w", name, err)
	}
	if records != nil {
		sum := sha256.Sum256(data)
		digest := base64.RawURLEncoding.EncodeToString(sum[:])
		*records = append(*records, fmt.Sprintf("%s,sha256=%s,%d", name, digest, len(data)))
	}
	return nil
}
