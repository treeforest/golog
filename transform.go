package golog

import (
	"reflect"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// wrapTransforms 按配置在 zapcore.Core 外层包装消息与条目变换核心。
// 若未配置任何有效钩子，直接返回原 core，保持零开销。
func wrapTransforms(cfg *Config, core zapcore.Core) zapcore.Core {
	msgFns := compactTransforms(cfg.MessageTransforms)
	entryFns := compactTransforms(cfg.EntryTransforms)
	if len(msgFns) == 0 && len(entryFns) == 0 {
		return core
	}
	return &transformCore{
		Core:            core,
		msgTransforms:   msgFns,
		entryTransforms: entryFns,
	}
}

func compactTransforms[T any](fns []T) []T {
	if len(fns) == 0 {
		return nil
	}
	out := make([]T, 0, len(fns))
	for _, fn := range fns {
		if !reflect.ValueOf(fn).IsNil() {
			out = append(out, fn)
		}
	}
	return out
}

// transformCore 是工作在 Sampling 之后、Encoder 之前的 zapcore.Core 装饰器。
type transformCore struct {
	zapcore.Core
	msgTransforms   []MessageTransform
	entryTransforms []EntryTransform
	boundFields     []zapcore.Field
}

// With 派生附加结构化字段的新 Core。
// 仅配置 MessageTransform 时保留底层预编码快速路径；
// 配置了 EntryTransform 时暂存绑定字段，延后至 Write 阶段统一参与脱敏与审计。
func (c *transformCore) With(fields []zapcore.Field) zapcore.Core {
	if len(fields) == 0 {
		return c
	}
	if len(c.entryTransforms) == 0 {
		return &transformCore{
			Core:          c.Core.With(fields),
			msgTransforms: c.msgTransforms,
		}
	}
	combined := make([]zapcore.Field, len(c.boundFields)+len(fields))
	copy(combined, c.boundFields)
	copy(combined[len(c.boundFields):], fields)
	return &transformCore{
		Core:            c.Core,
		msgTransforms:   c.msgTransforms,
		entryTransforms: c.entryTransforms,
		boundFields:     combined,
	}
}

// Check 将自身注册到 CheckedEntry，确保 Write 必然经过变换逻辑。
func (c *transformCore) Check(entry zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(entry.Level) {
		return ce.AddCore(entry, c)
	}
	return ce
}

// Write 在编码输出前依次执行 MessageTransforms 与 EntryTransforms。
func (c *transformCore) Write(entry zapcore.Entry, fields []zapcore.Field) error {
	for _, fn := range c.msgTransforms {
		entry.Message = fn(entry.Message)
	}
	if len(c.entryTransforms) == 0 {
		return c.Core.Write(entry, fields)
	}

	allZap := mergeZapFields(c.boundFields, fields)
	origFields := zapFieldsToEntryFields(allZap)
	workFields := make([]Field, len(origFields))
	copy(workFields, origFields)

	logEntry := LogEntry{
		Level:      levelFromZap(entry.Level),
		Time:       entry.Time,
		LoggerName: entry.LoggerName,
		Message:    entry.Message,
		Fields:     workFields,
	}
	for _, fn := range c.entryTransforms {
		fn(&logEntry)
	}

	entry.Message = logEntry.Message
	outFields := applyEntryFields(allZap, origFields, logEntry.Fields)
	return c.Core.Write(entry, outFields)
}

func mergeZapFields(bound, call []zapcore.Field) []zapcore.Field {
	if len(bound) == 0 {
		return call
	}
	if len(call) == 0 {
		return bound
	}
	merged := make([]zapcore.Field, len(bound)+len(call))
	copy(merged, bound)
	copy(merged[len(bound):], call)
	return merged
}

func zapFieldsToEntryFields(fields []zapcore.Field) []Field {
	if len(fields) == 0 {
		return nil
	}
	enc := zapcore.NewMapObjectEncoder()
	out := make([]Field, len(fields))
	for i, f := range fields {
		f.AddTo(enc)
		out[i] = Field{
			Key:   f.Key,
			Value: enc.Fields[f.Key],
		}
	}
	return out
}

func applyEntryFields(origZap []zapcore.Field, origEntry, modified []Field) []zapcore.Field {
	if len(modified) == 0 {
		return nil
	}
	out := make([]zapcore.Field, len(modified))
	sameLen := len(modified) == len(origZap)
	for i, f := range modified {
		if sameLen && f.Key == origEntry[i].Key && sameComparableValue(f.Value, origEntry[i].Value) {
			out[i] = origZap[i]
			continue
		}
		out[i] = zap.Any(f.Key, f.Value)
	}
	return out
}

func sameComparableValue(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	ta := reflect.TypeOf(a)
	if ta == nil || ta != reflect.TypeOf(b) || !ta.Comparable() {
		return false
	}
	return a == b
}
