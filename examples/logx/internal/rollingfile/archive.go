package rollingfile

import (
	"compress/gzip"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type archiveTemp interface {
	io.WriteCloser
	Name() string
}

type gzipOps struct {
	open       func(string) (io.ReadCloser, error)
	createTemp func(string, string) (archiveTemp, error)
	rename     func(string, string) error
	remove     func(string) error
}

func localGzipOps() gzipOps {
	return gzipOps{
		open:       func(path string) (io.ReadCloser, error) { return os.Open(path) },
		createTemp: createArchiveTemp,
		rename:     os.Rename,
		remove:     os.Remove,
	}
}

func createArchiveTemp(dir, pattern string) (archiveTemp, error) {
	for range 10 {
		path := filepath.Join(dir, strings.Replace(pattern, "*", rand.Text(), 1))
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
	}
	return nil, os.ErrExist
}

func compressFile(path string, ops gzipOps) error {
	input, err := ops.open(path)
	if err != nil {
		return err
	}
	output, err := ops.createTemp(filepath.Dir(path), ".logx-gzip-*.tmp")
	if err != nil {
		return errors.Join(err, input.Close())
	}
	temp := output.Name()
	writer := gzip.NewWriter(output)
	_, copyErr := io.Copy(writer, input)
	// 发布前完成压缩流并关闭两个文件，Windows 才允许删除输入文件。
	if err := errors.Join(copyErr, writer.Close(), output.Close(), input.Close()); err != nil {
		_ = ops.remove(temp)
		return err
	}
	if err := ops.rename(temp, path+".gz"); err != nil {
		_ = ops.remove(temp)
		return err
	}
	return ops.remove(path)
}
