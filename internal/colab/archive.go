// archive.go safely packs local directories and unpacks remote tar.gz artifact streams.
package colab

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var excludedSyncDirs = map[string]bool{
	".git": true, ".venv": true, "venv": true, "node_modules": true,
	"__pycache__": true, ".mypy_cache": true, ".pytest_cache": true,
	".ruff_cache": true, ".idea": true, ".vscode": true,
}

var excludedSyncFiles = map[string]bool{
	".DS_Store": true, "colabgpu": true, "colabgpu.exe": true,
}

// PackDirTarGz archives srcDir as tar.gz, skipping virtualenvs, caches, and .git metadata.
func PackDirTarGz(srcDir string, w io.Writer) (int, error) {
	absRoot, err := filepath.Abs(srcDir)
	if err != nil {
		return 0, err
	}
	gw := gzip.NewWriter(w)
	tw := tar.NewWriter(gw)
	count := 0
	walkErr := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != absRoot && excludedSyncDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if excludedSyncFiles[d.Name()] || strings.HasSuffix(d.Name(), ".pyc") || !d.Type().IsRegular() {
			return nil
		}
		if addErr := writeTarFile(tw, absRoot, path); addErr != nil {
			return addErr
		}
		count++
		return nil
	})
	if walkErr != nil {
		_ = tw.Close()
		_ = gw.Close()
		return 0, walkErr
	}
	if err := tw.Close(); err != nil {
		_ = gw.Close()
		return 0, err
	}
	return count, gw.Close()
}

func writeTarFile(tw *tar.Writer, root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	hdr, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	hdr.Name = filepath.ToSlash(rel)
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(tw, f)
	return err
}

// UnpackTarGz extracts a tar.gz stream into dstDir while rejecting path-traversal or symlink entries.
func UnpackTarGz(r io.Reader, dstDir string) (int, error) {
	absDst, err := filepath.Abs(dstDir)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(absDst, 0755); err != nil {
		return 0, err
	}
	gr, err := gzip.NewReader(r)
	if err != nil {
		return 0, err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	count := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return count, nil
		}
		if err != nil {
			return count, err
		}
		target, err := safeExtractPath(absDst, hdr.Name)
		if err != nil {
			return count, err
		}
		if target == "" {
			continue
		}
		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, 0755); err != nil {
				return count, err
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			return count, fmt.Errorf("unsupported archive entry %q", hdr.Name)
		}
		if err := extractRegularFile(tr, target, os.FileMode(hdr.Mode)&0777); err != nil {
			return count, err
		}
		count++
	}
}

func safeExtractPath(absDst, name string) (string, error) {
	cleaned := filepath.Clean(filepath.FromSlash(name))
	if cleaned == "." {
		return "", nil
	}
	if filepath.IsAbs(name) || filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return "", fmt.Errorf("unsafe archive path %q", name)
	}
	target := filepath.Join(absDst, cleaned)
	rel, err := filepath.Rel(absDst, target)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("archive path escapes destination: %q", name)
	}
	return target, nil
}

func extractRegularFile(r io.Reader, target string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	if mode == 0 {
		mode = 0644
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(f, r)
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
