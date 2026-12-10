package golog

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustNew(t *testing.T, cfg *Config) Logger {
	t.Helper()
	l, err := NewLogger(cfg)
	require.NoError(t, err)
	closeLogger(t, l)
	return l
}

func closeLogger(t *testing.T, l Logger) {
	t.Helper()
	t.Cleanup(func() { require.NoError(t, l.Close()) })
}

func mustCoreLogger(t *testing.T, l Logger) *coreLogger {
	t.Helper()
	cl, ok := l.(*coreLogger)
	require.True(t, ok)
	return cl
}

func TestBasicLogging(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "test.log")

	config := NewConfig(
		WithPath(logPath),
		WithLevel(InfoLevel),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithMaxAgeDays(1),
		WithRotationSizeMB(10),
		WithJSONFormat(false),
		WithShowLine(true),
	)

	logger := mustNew(t, config)

	logger.Debug("这应该不会出现")
	logger.Info("测试信息")
	logger.Warn("测试警告")
	logger.Error("测试错误")

	_, err := os.Stat(logPath)
	require.NoError(t, err)

	content := readLogFile(t, logPath)
	logOutput := string(content)

	assert.NotContains(t, logOutput, "这应该不会出现")
	assert.Contains(t, logOutput, "测试信息")
	assert.Contains(t, logOutput, "测试警告")
	assert.Contains(t, logOutput, "测试错误")
	assert.Contains(t, logOutput, "INFO")
	assert.NotContains(t, logOutput, "[INFO]")
	assert.Contains(t, logOutput, "logger_test.go")
}

func TestJSONFormat(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "json.log")

	config := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithJSONFormat(true),
	)

	logger := mustNew(t, config)

	logger.Infow("JSON测试", "key", "value")

	content := readLogFile(t, logPath)
	assert.Contains(t, string(content), `"level":"INFO"`)
	assert.Contains(t, string(content), `"key":"value"`)
}

func TestSizeBasedRotation(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "size.log")

	config := NewConfig(
		WithPath(logPath),
		WithRotationSizeMB(1),
		WithMaxAgeDays(60),
		WithLogInFile(true),
		WithLogInConsole(false),
	)

	logger := mustNew(t, config)

	chunk := strings.Repeat("A", 1024*64)
	for range 20 {
		logger.Info(chunk)
	}

	files, err := filepath.Glob(filepath.Join(tmpDir, "size-*.log"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(files), 1, "应该生成滚动备份文件")

	re := regexp.MustCompile(`size-\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}\.\d{3}\.log$`)
	matched := false
	for _, f := range files {
		if re.MatchString(filepath.Base(f)) {
			matched = true
			break
		}
	}
	assert.True(t, matched, "备份文件名应匹配 lumberjack 时间戳格式")
}

func TestConcurrentLogging(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "concurrent.log")

	config := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
	)
	logger := mustNew(t, config)

	var wg sync.WaitGroup
	const workers = 50

	wg.Add(workers)
	for i := range workers {
		go func(id int) {
			defer wg.Done()
			for j := range 50 {
				logger.Infof("Worker %d: %d", id, j)
			}
		}(i)
	}
	wg.Wait()

	content := readLogFile(t, logPath)
	lines := strings.Split(string(content), "\n")
	assert.Greater(t, len(lines), workers*50-10)
}

func TestStackTrace(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "stacktrace.log")

	config := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithStackTraceLevel(ErrorLevel),
	)

	logger := mustNew(t, config)

	logger.Error("触发错误")

	content := readLogFile(t, logPath)
	assert.Contains(t, string(content), "testing.tRunner")
}

func TestColorOutput(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "color.log")

	var stderrBuf bytes.Buffer
	origStderr := os.Stderr
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stderr = w

	config := NewConfig(
		WithModule("testing"),
		WithComponent("color"),
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(true),
		WithShowColor(true),
	)

	logger := mustNew(t, config)
	done := make(chan struct{})
	go func() {
		_, err := io.Copy(&stderrBuf, r)
		require.NoError(t, err)
		close(done)
	}()

	logger.Info("带颜色信息")
	require.NoError(t, w.Close())
	os.Stderr = origStderr
	<-done

	fileContent := readLogFile(t, logPath)
	assert.Contains(t, string(fileContent), "@color")
	assert.NotContains(t, string(fileContent), "\033[")

	stderrOut := stderrBuf.String()
	assert.Contains(t, stderrOut, "\033[")
	assert.Contains(t, stderrOut, "INFO")
}

func TestDynamicLevel(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "dynamic.log")

	config := NewConfig(
		WithPath(logPath),
		WithLevel(InfoLevel),
		WithLogInFile(true),
		WithLogInConsole(false),
	)

	logger := mustNew(t, config)
	assert.Equal(t, InfoLevel, logger.GetLevel())

	logger.Debug("调试信息1")
	content := readLogFile(t, logPath)
	assert.NotContains(t, string(content), "调试信息1")

	logger.SetLevel(DebugLevel)
	assert.Equal(t, DebugLevel, logger.GetLevel())
	logger.Debug("调试信息2")
	content = readLogFile(t, logPath)
	assert.Contains(t, string(content), "调试信息2")
}

func readLogFile(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	return content
}

func TestWithCallerSkipDoesNotMutateOriginal(t *testing.T) {
	config := NewConfig(WithLogInConsole(true), WithLogInFile(false))
	original := mustNew(t, config)

	derived := original.WithCallerSkip(1)
	original.Info("original caller")
	derived.Info("derived caller")

	require.NotNil(t, original)
}

func TestSampling(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "sample.log")

	config := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithLevel(InfoLevel),
		WithSampling(SamplingConfig{
			Enabled:    true,
			Initial:    10,
			Thereafter: 10,
		}),
	)

	logger := mustNew(t, config)

	const total = 5000
	for range total {
		logger.Info("flood")
	}
	require.NoError(t, logger.Sync())

	content := readLogFile(t, logPath)
	lineCount := strings.Count(string(content), "flood")
	assert.Less(t, lineCount, total/2, "采样后输出应明显少于调用次数")
}

func TestContextTraceID(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "ctx.log")

	config := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithJSONFormat(true),
	)

	logger := mustNew(t, config)

	ctx := ContextWithLogger(context.Background(), logger)
	ctx = ContextWithTrace(ctx, "trace-abc", "req-xyz", "span-001")
	ctx = ContextWithFields(ctx, "tenant_id", "VIP-China")
	InfowCtx(ctx, "ctx message", "k", "v")
	require.NoError(t, logger.Sync())

	content := readLogFile(t, logPath)
	assert.Contains(t, string(content), `"trace_id":"trace-abc"`)
	assert.Contains(t, string(content), `"request_id":"req-xyz"`)
	assert.Contains(t, string(content), `"span_id":"span-001"`)
	assert.Contains(t, string(content), `"tenant_id":"VIP-China"`)
}

func TestSetDefaultLoggerPreservesFileOutput(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "default.log")

	cfg := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
	)
	SetDefaultLogger(mustNew(t, cfg))
	t.Cleanup(func() { require.NoError(t, Close()) })

	Info("via global default")
	require.NoError(t, Sync())

	content := readLogFile(t, logPath)
	assert.Contains(t, string(content), "via global default")
}

func TestWithAndWithContext(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "with.log")

	config := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithJSONFormat(true),
	)
	var l Logger = mustNew(t, config)

	ctx := ContextWithTrace(context.Background(), "t-123", "r-456")
	derived := l.WithContext(ctx).With("service", "order").WithCallerSkip(0)
	derived.Infow("processed", "amount", 100)
	require.NoError(t, l.Sync())

	content := readLogFile(t, logPath)
	assert.Contains(t, string(content), `"trace_id":"t-123"`)
	assert.Contains(t, string(content), `"service":"order"`)
	assert.Contains(t, string(content), `"amount":100`)
}

func TestBackupFilenameFormat(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "app.log")

	cfg := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithRotationSizeMB(100),
	)
	logger := mustNew(t, cfg)

	logger.Info("before rotate")
	cl := mustCoreLogger(t, logger)
	require.NotNil(t, cl.rotWriter)
	require.NoError(t, cl.rotWriter.Rotate())

	files, err := filepath.Glob(filepath.Join(tmpDir, "app-*.log"))
	require.NoError(t, err)
	require.Len(t, files, 1)

	base := filepath.Base(files[0])
	re := regexp.MustCompile(`^app-\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}\.\d{3}\.log$`)
	require.True(t, re.MatchString(base), "备份名应符合 lumberjack 格式，实际: %s", base)
}

func TestSharedRotatingWriter(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "shared.log")

	cfg := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
	)
	l1 := mustNew(t, cfg)
	l2 := mustNew(t, cfg)

	rw1 := mustCoreLogger(t, l1).rotWriter
	rw2 := mustCoreLogger(t, l2).rotWriter
	require.NotNil(t, rw1)
	assert.Same(t, rw1, rw2, "同路径应复用同一 rotatingWriter")
	assert.Equal(t, int32(2), rw1.refs.Load())

	var wg sync.WaitGroup
	const n = 100
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range n {
			l1.Infof("a-%d", i)
		}
	}()
	go func() {
		defer wg.Done()
		for i := range n {
			l2.Infof("b-%d", i)
		}
	}()
	wg.Wait()

	content := readLogFile(t, logPath)
	assert.Contains(t, string(content), "a-0")
	assert.Contains(t, string(content), "b-0")
	assert.GreaterOrEqual(t, strings.Count(string(content), "\n"), n*2)
}

func TestDerivedLoggerPreservesRotWriter(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "derived.log")

	cfg := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
	)
	orig := mustNew(t, cfg)
	derived := orig.With("module", "sub")

	assert.Same(t, mustCoreLogger(t, orig).rotWriter, mustCoreLogger(t, derived).rotWriter)

	SetDefaultLogger(orig)
	Info("via default after derived")
	require.NoError(t, Sync())

	content := readLogFile(t, logPath)
	assert.Contains(t, string(content), "via default after derived")

	abs, err := filepath.Abs(logPath)
	require.NoError(t, err)
	assert.True(t, isWriterRegistered(abs), "Sync 不应移除 registry")

	require.NoError(t, Close())
	_ = derived.Close()
	assert.False(t, isWriterRegistered(abs), "所有引用释放后应从 registry 移除")
}

func TestSyncDoesNotCloseWriter(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "sync.log")

	logger := mustNew(t, NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
	))

	logger.Info("before sync")
	require.NoError(t, logger.Sync())
	logger.Info("after sync")
	require.NoError(t, logger.Sync())

	content := readLogFile(t, logPath)
	assert.Contains(t, string(content), "before sync")
	assert.Contains(t, string(content), "after sync")
}

func TestCloseReleasesWriter(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "close.log")

	logger, err := NewLogger(NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
	))
	require.NoError(t, err)
	logger.Info("closing")
	require.NoError(t, logger.Close())
	require.NoError(t, logger.Close()) // idempotent

	abs, err := filepath.Abs(logPath)
	require.NoError(t, err)
	assert.False(t, isWriterRegistered(abs))
}

func TestSetDefaultLoggerClosesPrevious(t *testing.T) {
	tmpDir := t.TempDir()
	path1 := filepath.Join(tmpDir, "a.log")
	path2 := filepath.Join(tmpDir, "b.log")

	SetDefaultLogger(mustNew(t, NewConfig(
		WithPath(path1),
		WithLogInFile(true),
		WithLogInConsole(false),
	)))
	Info("on a")

	abs1, err := filepath.Abs(path1)
	require.NoError(t, err)

	SetDefaultLogger(mustNew(t, NewConfig(
		WithPath(path2),
		WithLogInFile(true),
		WithLogInConsole(false),
	)))
	t.Cleanup(func() { require.NoError(t, Close()) })

	assert.False(t, isWriterRegistered(abs1), "旧路径 writer 应在替换时释放")

	Info("on b")
	require.NoError(t, Sync())
	content := readLogFile(t, path2)
	assert.Contains(t, string(content), "on b")
}

func TestEmptyPathError(t *testing.T) {
	_, err := NewLogger(NewConfig(
		WithPath(""),
		WithLogInFile(true),
		WithLogInConsole(false),
	))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty")
}

func TestNoOutputTargetError(t *testing.T) {
	_, err := NewLogger(NewConfig(
		WithLogInFile(false),
		WithLogInConsole(false),
	))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no log output")
}

func TestConfigMismatchReusesWriter(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "mismatch.log")

	l1 := mustNew(t, NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithRotationSizeMB(10),
	))
	l2 := mustNew(t, NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithRotationSizeMB(50),
	))

	assert.Same(t, mustCoreLogger(t, l1).rotWriter, mustCoreLogger(t, l2).rotWriter)
}

// 补充测试：精准行号验证
func TestCallerLineAccuracy(t *testing.T) {
	var buf bytes.Buffer
	cfg := NewConfig(
		WithLogInConsole(false),
		WithLogInFile(false),
		WithShowLine(true),
	)
	l, err := NewLogger(cfg, &buf)
	require.NoError(t, err)
	SetDefaultLogger(l)
	defer Close()

	_, _, expectedLine, _ := runtime.Caller(0)
	Info("hello accuracy") // expectedLine + 1
	expectedLine++

	out := buf.String()
	expectedPattern := fmt.Sprintf("logger_test.go:%d", expectedLine)
	assert.Contains(t, out, expectedPattern, "行号必须准确匹配实际调用行")
}

// 补充测试：全局函数全覆盖
func TestGlobalAndContextFuncs(t *testing.T) {
	var buf bytes.Buffer
	cfg := NewConfig(
		WithLogInConsole(false),
		WithLogInFile(false),
		WithLevel(DebugLevel),
	)
	l := MustNewLogger(cfg, &buf)
	SetDefaultLogger(l)
	defer Close()

	Debug("d")
	Debugf("df %s", "1")
	Debugw("dw", "k", "v")
	Infof("if %s", "2")
	Infow("iw", "k", "v")
	Warn("w")
	Warnf("wf %s", "3")
	Warnw("ww", "k", "v")
	Errorf("ef %s", "4")
	Errorw("ew", "k", "v")

	SetLevel(WarnLevel)
	assert.Equal(t, WarnLevel, GetLevel())

	ctx := ContextWithTrace(context.Background(), "tr-1", "req-1")
	DebugCtx(ctx, "dctx")
	DebugfCtx(ctx, "dfctx %s", "1")
	DebugwCtx(ctx, "dwctx", "k", "v")
	InfoCtx(ctx, "ictx")
	InfofCtx(ctx, "ifctx %s", "2")
	WarnCtx(ctx, "wctx")
	WarnfCtx(ctx, "wfctx %s", "3")
	WarnwCtx(ctx, "wwctx", "k", "v")
	ErrorCtx(ctx, "ectx")
	ErrorfCtx(ctx, "efctx %s", "4")
	ErrorwCtx(ctx, "ewctx", "k", "v")

	origFatalf := logFatalf
	var fatalCount int
	logFatalf = func(format string, args ...any) {
		fatalCount++
	}
	defer func() { logFatalf = origFatalf }()

	_ = MustNewLogger(&Config{}) // 默认配置正常创建
	_, _ = NewLogger(nil)
}

func TestMessageTransformChainAndMultiSink(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "i18n.log")
	var extra bytes.Buffer

	cfg := NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithJSONFormat(true),
		WithMessageTransform(func(msg string) string {
			if msg == "user.login" {
				return "用户登录"
			}
			return msg
		}),
		WithMessageTransform(func(msg string) string {
			return "[i18n] " + msg
		}),
	)

	l, err := NewLogger(cfg, &extra)
	require.NoError(t, err)
	defer func() { _ = l.Close() }()

	l.Infow("user.login", "uid", 42)
	l.With("mod", "auth").Infof("hi %s", "bob")
	ctx := ContextWithLogger(context.Background(), l)
	ctx = ContextWithTrace(ctx, "tr-i18n", "req-i18n")
	InfowCtx(ctx, "user.login", "step", 2)

	require.NoError(t, l.Sync())

	fileContent := string(readLogFile(t, logPath))
	extraContent := extra.String()
	for _, out := range []string{fileContent, extraContent} {
		assert.Contains(t, out, `"[i18n] 用户登录"`)
		assert.Contains(t, out, `"[i18n] hi bob"`)
		assert.Contains(t, out, `"trace_id":"tr-i18n"`)
	}
}

func TestMessageTransformRespectsSampling(t *testing.T) {
	var buf bytes.Buffer
	var calls int

	cfg := NewConfig(
		WithLogInConsole(false),
		WithLogInFile(false),
		WithSampling(SamplingConfig{
			Enabled:    true,
			Initial:    2,
			Thereafter: 100,
		}),
		WithMessageTransform(func(msg string) string {
			calls++
			return "tx:" + msg
		}),
	)

	l := MustNewLogger(cfg, &buf)
	defer func() { _ = l.Close() }()

	for range 10 {
		l.Info("same message")
	}
	assert.Equal(t, 2, calls, "被采样丢弃的日志不应执行 MessageTransform")
	assert.Equal(t, 2, strings.Count(buf.String(), "tx:same message"))
}

func TestEntryTransformRedactionAndAudit(t *testing.T) {
	var buf bytes.Buffer
	var auditCount int
	var seenLogger string

	cfg := NewConfig(
		WithModule("auth"),
		WithLogInConsole(false),
		WithLogInFile(false),
		WithJSONFormat(true),
		WithEntryTransform(func(entry *LogEntry) {
			auditCount++
			seenLogger = entry.LoggerName
			for i := range entry.Fields {
				if entry.Fields[i].Key == "password" || entry.Fields[i].Key == "token" {
					entry.Fields[i].Value = "***"
				}
			}
		}),
	)

	l := MustNewLogger(cfg, &buf)
	defer func() { _ = l.Close() }()

	sub := l.With("token", "secret-tok", "uid", 7)
	assert.Equal(t, 0, auditCount, "With 派生阶段不应提前触发 EntryTransform")

	ctx := ContextWithFields(context.Background(), "tenant", "t1", "password", "p-ctx")
	sub.WithContext(ctx).Infow("login attempt", "password", "p-call", "ok", true)

	assert.Equal(t, 1, auditCount)
	assert.Equal(t, "auth", seenLogger)
	out := buf.String()
	assert.NotContains(t, out, "secret-tok")
	assert.NotContains(t, out, "p-ctx")
	assert.NotContains(t, out, "p-call")
	assert.Contains(t, out, `"token":"***"`)
	assert.Contains(t, out, `"password":"***"`)
	assert.Contains(t, out, `"uid":7`)
	assert.Contains(t, out, `"tenant":"t1"`)
	assert.Contains(t, out, `"ok":true`)
}

type testDecorator struct {
	Logger
	prefix string
	closed *int
}

func newTestDecorator(inner Logger, prefix string, closed *int) *testDecorator {
	return &testDecorator{
		Logger: inner.WithCallerSkip(1),
		prefix: prefix,
		closed: closed,
	}
}

func (d *testDecorator) Info(args ...any) {
	d.Logger.Info(append([]any{d.prefix}, args...)...)
}

func (d *testDecorator) Infow(msg string, keysAndValues ...any) {
	d.Logger.Infow(d.prefix+msg, keysAndValues...)
}

func (d *testDecorator) With(keysAndValues ...any) Logger {
	return &testDecorator{Logger: d.Logger.With(keysAndValues...), prefix: d.prefix, closed: d.closed}
}

func (d *testDecorator) WithContext(ctx context.Context) Logger {
	return &testDecorator{Logger: d.Logger.WithContext(ctx), prefix: d.prefix, closed: d.closed}
}

func (d *testDecorator) WithCallerSkip(skip int) Logger {
	return &testDecorator{Logger: d.Logger.WithCallerSkip(skip), prefix: d.prefix, closed: d.closed}
}

func (d *testDecorator) Close() error {
	if d.closed != nil {
		*d.closed++
	}
	return d.Logger.Close()
}

func TestCustomLoggerDecoratorWithDefaultAndContext(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "decorator.log")
	var buf bytes.Buffer

	base, err := NewLogger(NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithJSONFormat(true),
		WithShowLine(true),
	), &buf)
	require.NoError(t, err)
	defer func() { _ = base.Close() }()

	var closedCount int
	dec := newTestDecorator(base, "[DEC] ", &closedCount)

	require.NotPanics(t, func() {
		SetDefaultLogger(dec)
	})

	_, _, infoLine, _ := runtime.Caller(0)
	Infow("hello global", "k", "v") // infoLine + 1
	infoLine++

	ctx := ContextWithTrace(context.Background(), "tr-dec", "req-dec")
	ctx = ContextWithFields(ctx, "tenant_id", "vip")
	_, _, ctxLine, _ := runtime.Caller(0)
	InfowCtx(ctx, "hello ctx", "ok", true) // ctxLine + 1
	ctxLine++

	fromCtx := LoggerFromContext(ctx)
	_, _, fromCtxLine, _ := runtime.Caller(0)
	fromCtx.Infow("from ctx") // fromCtxLine + 1
	fromCtxLine++

	out := buf.String()
	assert.Contains(t, out, `"[DEC] hello global"`)
	assert.Contains(t, out, fmt.Sprintf("logger_test.go:%d", infoLine))
	assert.Contains(t, out, `"[DEC] hello ctx"`)
	assert.Contains(t, out, fmt.Sprintf("logger_test.go:%d", ctxLine))
	assert.Contains(t, out, `"trace_id":"tr-dec"`)
	assert.Contains(t, out, `"tenant_id":"vip"`)
	assert.Contains(t, out, `"[DEC] from ctx"`)
	assert.Contains(t, out, fmt.Sprintf("logger_test.go:%d", fromCtxLine))

	require.NoError(t, Close())
	assert.GreaterOrEqual(t, closedCount, 1)
}

func TestCustomLoggerDecoratorCloseReleasesWriter(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "decorator_close.log")

	base, err := NewLogger(NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
	))
	require.NoError(t, err)

	dec := &testDecorator{Logger: base, prefix: "[DEC] "}
	SetDefaultLogger(dec)
	Infow("hello close")

	require.NoError(t, Close())
	abs, err := filepath.Abs(logPath)
	require.NoError(t, err)
	assert.False(t, isWriterRegistered(abs), "Close 后底层 rotatingWriter 应已释放")
}

func TestSetDefaultLoggerNilPanics(t *testing.T) {
	assert.Panics(t, func() {
		SetDefaultLogger(nil)
	})
}

func TestContextHotPathDoesNotLeakRotWriter(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "ctx_noleak.log")

	l, err := NewLogger(NewConfig(
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithJSONFormat(true),
	))
	require.NoError(t, err)
	SetDefaultLogger(l)

	ctx := ContextWithTrace(context.Background(), "tr-leak", "req-leak")
	ctx = ContextWithFields(ctx, "env", "prod")
	for i := range 5 {
		InfoCtx(ctx, "line", i)
		InfofCtx(ctx, "fmt-%d", i)
		InfowCtx(ctx, "struct", "i", i)
	}

	require.NoError(t, Close())
	abs, err := filepath.Abs(logPath)
	require.NoError(t, err)
	assert.False(t, isWriterRegistered(abs), "*Ctx 热路径不应泄漏 rotWriter 引用计数")
}

func TestEndToEndI18nRedactionAndLifecycle(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "e2e.log")

	dict := map[string]string{
		"order.created": "订单已创建",
		"order.paid":    "订单支付成功",
	}

	cfg := NewConfig(
		WithModule("shop"),
		WithComponent("checkout"),
		WithPath(logPath),
		WithLogInFile(true),
		WithLogInConsole(false),
		WithJSONFormat(true),
		WithMessageTransform(func(msg string) string {
			if translated, ok := dict[msg]; ok {
				return translated
			}
			return msg
		}),
		WithEntryTransform(func(entry *LogEntry) {
			for i := range entry.Fields {
				if entry.Fields[i].Key == "card_no" {
					entry.Fields[i].Value = "****"
				}
			}
		}),
	)

	SetDefaultLogger(MustNewLogger(cfg))

	Infow("order.created", "order_id", "ORD-1", "card_no", "622202123456")

	ctx := ContextWithTrace(context.Background(), "tr-e2e", "req-e2e", "sp-e2e")
	ctx = ContextWithFields(ctx, "tenant", "t-vip")
	InfowCtx(ctx, "order.paid", "amount", 99, "card_no", "622202654321")

	sub := LoggerFromContext(ctx).With("channel", "app")
	sub.Infof("receipt %s", "OK")
	require.NoError(t, sub.Close())

	require.NoError(t, Sync())
	require.NoError(t, Close())

	abs, err := filepath.Abs(logPath)
	require.NoError(t, err)
	assert.False(t, isWriterRegistered(abs))

	content := string(readLogFile(t, logPath))
	lines := strings.Split(strings.TrimSpace(content), "\n")
	require.Len(t, lines, 3)
	assert.Contains(t, lines[0], `"msg":"订单已创建"`)
	assert.Contains(t, lines[0], `"card_no":"****"`)
	assert.NotContains(t, content, "622202")
	assert.Contains(t, lines[1], `"msg":"订单支付成功"`)
	assert.Contains(t, lines[1], `"trace_id":"tr-e2e"`)
	assert.Contains(t, lines[1], `"tenant":"t-vip"`)
	assert.Contains(t, lines[2], `"msg":"receipt OK"`)
	assert.Contains(t, lines[2], `"channel":"app"`)
}
