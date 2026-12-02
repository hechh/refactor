package logx

import (
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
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
		open: func(path string) (io.ReadCloser, error) { return os.Open(path) },
		createTemp: func(dir, pattern string) (archiveTemp, error) {
			return os.CreateTemp(dir, pattern)
		},
		rename: os.Rename,
		remove: os.Remove,
	}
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
