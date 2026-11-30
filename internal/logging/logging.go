// Package logging 构建 DeLens 服务的 zap 日志器。
//
// 按输出目标区分显示格式（参考 uniweops 日志处理方式）：
//   - stdout：使用终端友好的 Console 编码（支持 TTY 自动着色与可读耗时格式）。
//   - file：使用结构化 JSON 编码，并支持基于 lumberjack 的按大小轮转、过期清理与 gzip 压缩归档。
package logging

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

const (
	defaultTimeLayout = "2006-01-02 15:04:05.000"
	defaultMaxSizeMB  = 100
)

// Config 定义日志级别、文件输出与轮转归档参数。
type Config struct {
	// Level 是日志级别（debug、info、warn、error），为空时默认 info。
	Level string
	// File 是日志文件路径；为空时仅输出到 stdout。
	File string
	// Rotation 控制是否开启日志文件轮转。
	Rotation bool
	// MaxSize 是单个日志文件的最大体积（MiB）；开启轮转且未指定正数时默认 100。
	MaxSize int
	// MaxAge 是旧日志文件的最大保留天数；0 表示不按天数清理。
	MaxAge int
	// MaxBackups 是最多保留的旧日志文件数；0 表示不限制数量。
	MaxBackups int
	// Compress 控制是否对轮转后的旧日志文件进行 gzip 压缩归档。
	Compress bool

	// Stdout 可选注入标准输出目标（用于测试）；为空时写入 os.Stdout。
	Stdout io.Writer
	// ColorStdout 可选强制指定 stdout 是否启用级别着色；为空时自动检测是否为终端。
	ColorStdout *bool
}

// New 根据 cfg 创建日志器，并返回幂等的资源关闭函数。
func New(cfg Config) (*zap.Logger, func() error, error) {
	levelText := strings.TrimSpace(cfg.Level)
	if levelText == "" {
		levelText = "info"
	}
	var lvl zapcore.Level
	if err := lvl.UnmarshalText([]byte(levelText)); err != nil {
		return nil, nil, fmt.Errorf("日志级别无效 %q：%w", cfg.Level, err)
	}
	atomicLevel := zap.NewAtomicLevelAt(lvl)

	stdoutWriter := cfg.Stdout
	if stdoutWriter == nil {
		stdoutWriter = os.Stdout
	}
	colorStdout := isTerminalWriter(stdoutWriter)
	if cfg.ColorStdout != nil {
		colorStdout = *cfg.ColorStdout
	}

	consoleEncCfg := baseEncoderConfig()
	consoleEncCfg.EncodeDuration = zapcore.StringDurationEncoder
	if colorStdout {
		consoleEncCfg.EncodeLevel = zapcore.CapitalColorLevelEncoder
	} else {
		consoleEncCfg.EncodeLevel = zapcore.CapitalLevelEncoder
	}
	consoleEncoder := zapcore.NewConsoleEncoder(consoleEncCfg)

	stdoutSyncer := toWriteSyncer(stdoutWriter)
	cores := []zapcore.Core{
		zapcore.NewCore(consoleEncoder, stdoutSyncer, atomicLevel),
	}

	var closers []func() error
	if filePath := strings.TrimSpace(cfg.File); filePath != "" {
		fileSyncer, closer, err := openFileSyncer(filePath, cfg)
		if err != nil {
			return nil, nil, err
		}
		if closer != nil {
			closers = append(closers, closer)
		}

		jsonEncCfg := baseEncoderConfig()
		jsonEncCfg.EncodeLevel = zapcore.CapitalLevelEncoder
		jsonEncCfg.EncodeDuration = zapcore.SecondsDurationEncoder
		jsonEncoder := zapcore.NewJSONEncoder(jsonEncCfg)

		cores = append(cores, zapcore.NewCore(jsonEncoder, fileSyncer, atomicLevel))
	}

	var core zapcore.Core
	if len(cores) == 1 {
		core = cores[0]
	} else {
		core = zapcore.NewTee(cores...)
	}

	logger := zap.New(core, zap.AddCaller(), zap.ErrorOutput(stdoutSyncer))
	var once sync.Once
	var closeErr error
	closeFn := func() error {
		once.Do(func() {
			var errs []error
			for _, fn := range closers {
				if err := fn(); err != nil {
					errs = append(errs, err)
				}
			}
			closeErr = errors.Join(errs...)
		})
		return closeErr
	}
	return logger, closeFn, nil
}

func baseEncoderConfig() zapcore.EncoderConfig {
	ec := zap.NewProductionEncoderConfig()
	ec.EncodeTime = zapcore.TimeEncoderOfLayout(defaultTimeLayout)
	ec.EncodeCaller = zapcore.ShortCallerEncoder
	return ec
}

func openFileSyncer(filePath string, cfg Config) (zapcore.WriteSyncer, func() error, error) {
	if dir := filepath.Dir(filePath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, nil, fmt.Errorf("创建日志目录 %s 失败：%w", dir, err)
		}
	}
	if cfg.Rotation {
		maxSize := cfg.MaxSize
		if maxSize <= 0 {
			maxSize = defaultMaxSizeMB
		}
		lj := &lumberjack.Logger{
			Filename:   filePath,
			MaxSize:    maxSize,
			MaxAge:     cfg.MaxAge,
			MaxBackups: cfg.MaxBackups,
			LocalTime:  true,
			Compress:   cfg.Compress,
		}
		return zapcore.AddSync(lj), lj.Close, nil
	}
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, nil, fmt.Errorf("打开日志文件 %s 失败：%w", filePath, err)
	}
	return zapcore.Lock(f), f.Close, nil
}

func toWriteSyncer(w io.Writer) zapcore.WriteSyncer {
	if ws, ok := w.(zapcore.WriteSyncer); ok {
		return zapcore.Lock(ws)
	}
	return zapcore.Lock(zapcore.AddSync(w))
}

func isTerminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}
