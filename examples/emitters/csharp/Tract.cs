// Minimal BCL-only tract-evidence/0.1 collector; copy this file into your project.
using System;
using System.Collections;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Reflection;
using System.Runtime.CompilerServices;
using System.Text;
using System.Text.Json;
using System.Threading.Tasks;

public static class Tract
{
    static readonly string File = Environment.GetEnvironmentVariable("TRACT_EVIDENCE") ?? "";
    static readonly string Run = File.Length == 0 ? "" : Guid.NewGuid().ToString("N");
    static readonly object Gate = new();
    static readonly Action<string, object?> Noop = (_, _) => { };
    static int _id;
    static Tract()
    {
        if (File.Length == 0) return;
        System.IO.File.WriteAllText(File, "", new UTF8Encoding(false));
        Write(new { type = "meta", spec = "tract-evidence/0.1", run_id = Run, sdk = "tract-csharp/0.1", ts = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds() });
    }
    static string Id() { lock (Gate) return $"{Run}-{++_id}"; }
    static void Write(object value)
    {
        if (File.Length == 0) return;
        lock (Gate) System.IO.File.AppendAllText(File, JsonSerializer.Serialize(value) + "\n", new UTF8Encoding(false));
    }

    // Find the application frame, including async state-machine frames, rather than
    // attributing an event to the collector or to a framework continuation.
    static Source Src()
    {
        foreach (var frame in new StackTrace(true).GetFrames() ?? Array.Empty<StackFrame>())
        {
            var method = frame.GetMethod();
            if (IsCollectorMethod(method)) continue;
            var file = frame.GetFileName();
            if (string.IsNullOrEmpty(file)) continue;
            return new Source(NormalizeSourcePath(file), frame.GetFileLineNumber(), NormalizeFunction(method?.Name == "MoveNext" ? method.DeclaringType?.Name ?? "" : method?.Name ?? ""));
        }
        return new Source("", 0, "");
    }
    static bool IsCollectorMethod(MethodBase? method)
    {
        for (var type = method?.DeclaringType; type != null; type = type.DeclaringType)
            if (type == typeof(Tract)) return true;
        return false;
    }
    sealed record Source(string file, int line, string func);

    public static string NormalizeSourcePath(string path) => NormalizeSourcePath(path, null);
    public static string NormalizeSourcePath(string path, string? repositoryRoot)
    {
        try
        {
            if (string.IsNullOrWhiteSpace(path)) return "";
            var full = PhysicalPath(path);
            if (!System.IO.File.Exists(full)) return "";
            var root = repositoryRoot ?? Environment.GetEnvironmentVariable("TRACT_SOURCE_ROOT");
            if (string.IsNullOrWhiteSpace(root)) root = RepositoryRootOf(Path.GetDirectoryName(full)!);
            if (string.IsNullOrWhiteSpace(root)) return "";
            root = PhysicalPath(root);
            if (!Directory.Exists(root)) return "";
            var relative = Path.GetRelativePath(root, full);
            if (Path.IsPathRooted(relative) || relative == ".." || relative.StartsWith(".." + Path.DirectorySeparatorChar, StringComparison.Ordinal)) return "";
            // On Unix a backslash is a literal filename character, not a separator.
            if (Path.DirectorySeparatorChar == '/' && relative.Contains('\\')) return "";
            return relative.Replace('\\', '/');
        }
        catch (Exception e) when (e is IOException || e is UnauthorizedAccessException || e is ArgumentException || e is NotSupportedException) { return ""; }
    }
    // Resolve aliases such as /tmp -> /private/tmp before containment checks.
    static string PhysicalPath(string path, int depth = 0)
    {
        if (depth > 32) throw new IOException("Too many symbolic links");
        var full = Path.GetFullPath(path);
        var prefix = Path.GetPathRoot(full) ?? throw new ArgumentException("Path has no root");
        var current = prefix;
        foreach (var part in full.Substring(prefix.Length).Split(new[] { Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar }, StringSplitOptions.RemoveEmptyEntries))
        {
            var candidate = Path.Combine(current, part);
            FileSystemInfo info = Directory.Exists(candidate) ? new DirectoryInfo(candidate) : new FileInfo(candidate);
            var target = info.ResolveLinkTarget(true);
            current = target == null ? candidate : PhysicalPath(target.FullName, depth + 1);
        }
        return Path.GetFullPath(current);
    }
    static string? RepositoryRootOf(string path)
    {
        var dir = Path.GetFullPath(path);
        while (!string.IsNullOrEmpty(dir))
        {
            var marker = Path.Combine(dir, ".git");
            if (Directory.Exists(marker) || System.IO.File.Exists(marker)) return dir;
            dir = Path.GetDirectoryName(dir);
        }
        return null;
    }
    public static string NormalizeFunction(string func)
    {
        if (string.IsNullOrEmpty(func)) return "";
        var lt = func.IndexOf('<'); var gt = lt >= 0 ? func.IndexOf('>', lt + 1) : -1;
        if (lt >= 0 && gt > lt + 1) return func.Substring(lt + 1, gt - lt - 1).TrimStart('<');
        return func;
    }
    public static void Snapshot(Action<string, object?> emit, string eventName, params (string Key, object? Value)[] fields)
    {
        if (emit == null) throw new ArgumentNullException(nameof(emit));
        if (ReferenceEquals(emit, Noop)) return;
        var data = new Dictionary<string, object?>(fields.Length);
        foreach (var field in fields) data[field.Key] = field.Value;
        emit(eventName, data);
    }
    public sealed class Spawned
    {
        public string Id { get; init; } = "";
        public Action<string, object?> Emit { get; init; } = (_, _) => { };
        public Action Finish { get; init; } = () => { };
    }
    static void RejectAsyncVoid(Delegate body)
    {
        if (body.Method.ReturnType == typeof(void) && body.Method.GetCustomAttribute<AsyncStateMachineAttribute>() != null)
            throw new ArgumentException("An async void delegate cannot be observed. Use RunAsync instead.", nameof(body));
    }
    public static void Scope(string name, Action<Action<string, object?>> body)
    {
        if (File.Length == 0) { body(Noop); return; }
        RejectAsyncVoid(body);
        var state = new ScopeState(name, Src());
        try { body(state.Emit); }
        catch (Exception e)
        {
            state.Fail(e);
            try { state.Close(); } catch { /* Preserve the original business exception. */ }
            throw;
        }
        state.Close();
    }
    public static void AsyncScope(string name, Action<Action<string, object?>, Func<string, Spawned>> body)
    {
        if (File.Length == 0) { body(Noop, _ => new Spawned()); return; }
        RejectAsyncVoid(body);
        var state = new ScopeState(name, Src());
        try { body(state.Emit, state.Spawn); }
        catch (Exception e)
        {
            state.Fail(e);
            try { state.Close(); } catch { /* Preserve the original business exception. */ }
            throw;
        }
        state.Close();
    }
    public static async Task RunAsync(string name, Func<Action<string, object?>, Task> body)
    {
        if (File.Length == 0) { await body(Noop).ConfigureAwait(false); return; }
        var state = new ScopeState(name, Src());
        try { await body(state.Emit).ConfigureAwait(false); }
        catch (Exception e)
        {
            state.Fail(e);
            try { state.Close(); } catch { /* Preserve the original business exception. */ }
            throw;
        }
        state.Close();
    }
    public static async Task RunAsync(string name, Func<Action<string, object?>, Func<string, Spawned>, Task> body)
    {
        if (File.Length == 0) { await body(Noop, _ => new Spawned()).ConfigureAwait(false); return; }
        var state = new ScopeState(name, Src());
        try { await body(state.Emit, state.Spawn).ConfigureAwait(false); }
        catch (Exception e)
        {
            state.Fail(e);
            try { state.Close(); } catch { /* Preserve the original business exception. */ }
            throw;
        }
        state.Close();
    }
    public static async Task<T> RunAsync<T>(string name, Func<Action<string, object?>, Task<T>> body)
    {
        if (File.Length == 0) return await body(Noop).ConfigureAwait(false);
        var state = new ScopeState(name, Src());
        T result;
        try { result = await body(state.Emit).ConfigureAwait(false); }
        catch (Exception e)
        {
            state.Fail(e);
            try { state.Close(); } catch { /* Preserve the original business exception. */ }
            throw;
        }
        state.Close();
        return result;
    }
    public static async Task<T> RunAsync<T>(string name, Func<Action<string, object?>, Func<string, Spawned>, Task<T>> body)
    {
        if (File.Length == 0) return await body(Noop, _ => new Spawned()).ConfigureAwait(false);
        var state = new ScopeState(name, Src());
        T result;
        try { result = await body(state.Emit, state.Spawn).ConfigureAwait(false); }
        catch (Exception e)
        {
            state.Fail(e);
            try { state.Close(); } catch { /* Preserve the original business exception. */ }
            throw;
        }
        state.Close();
        return result;
    }
    // Build a JSON-shaped snapshot once. Reject CLR values that System.Text.Json
    // would silently reinterpret (for example dates, enums, byte arrays or map keys).
    static object? JsonValue(object? value, HashSet<object> seen, int depth = 0)
    {
        if (depth > 64) throw new ArgumentException("JSON value is too deeply nested");
        if (value == null || value is bool) return value;
        if (value is string text) { ValidateText(text); return text; }
        if (value is JsonElement element) { ValidateElement(element); return element; }
        var type = value.GetType();
        // Collection subclasses may also carry custom converters. Check before
        // any collection branch can return a different representation.
        foreach (var attr in type.CustomAttributes)
            if (attr.AttributeType.Namespace == "System.Text.Json.Serialization") throw new ArgumentException("Custom JSON mapping is unsupported");
        if (type.IsEnum) throw new ArgumentException("Enums are not JSON values");
        if (value is double d) return double.IsFinite(d) ? d : throw new ArgumentException("Non-finite number");
        if (value is float f) return float.IsFinite(f) ? f : throw new ArgumentException("Non-finite number");
        if (value is byte || value is sbyte || value is short || value is ushort || value is int || value is uint || value is long || value is ulong || value is decimal) return value;
        if (value is Array clrArray && (clrArray.Rank != 1 || clrArray.GetLowerBound(0) != 0))
            throw new ArgumentException("Only zero-based one-dimensional arrays are supported");
        if (value is byte[] || value is char || type.Namespace?.StartsWith("System", StringComparison.Ordinal) == true && value is not IEnumerable)
            throw new ArgumentException("Value is not a native JSON value");
        if (!type.IsValueType && !seen.Add(value)) throw new ArgumentException("Cyclic value");
        try
        {
            if (value is IDictionary dictionary)
            {
                var obj = new Dictionary<string, object?>();
                foreach (DictionaryEntry item in dictionary)
                {
                    if (item.Key is not string key) throw new ArgumentException("JSON object keys must be strings");
                    ValidateText(key);
                    obj.Add(key, JsonValue(item.Value, seen, depth + 1));
                }
                return obj;
            }
            // Generic dictionaries such as ExpandoObject need object semantics,
            // even when they do not implement the non-generic IDictionary.
            foreach (var iface in type.GetInterfaces())
            {
                if (!iface.IsGenericType) continue;
                var generic = iface.GetGenericTypeDefinition();
                if (generic != typeof(IDictionary<,>) && generic != typeof(IReadOnlyDictionary<,>)) continue;
                if (iface.GetGenericArguments()[0] != typeof(string)) throw new ArgumentException("JSON object keys must be strings");
                var obj = new Dictionary<string, object?>();
                foreach (var item in (IEnumerable)value)
                {
                    if (item == null) throw new ArgumentException("Invalid dictionary entry");
                    var pair = item.GetType();
                    var key = pair.GetProperty("Key")?.GetValue(item) as string ?? throw new ArgumentException("JSON object keys must be strings");
                    ValidateText(key);
                    obj.Add(key, JsonValue(pair.GetProperty("Value")!.GetValue(item), seen, depth + 1));
                }
                return obj;
            }
            if (value is IEnumerable items)
            {
                var array = new List<object?>();
                foreach (var item in items) array.Add(JsonValue(item, seen, depth + 1));
                return array;
            }
            var result = new Dictionary<string, object?>();
            if (type.GetFields(BindingFlags.Instance | BindingFlags.Public).Length != 0)
                throw new ArgumentException("Public fields cannot be silently omitted");
            foreach (var property in type.GetProperties(BindingFlags.Instance | BindingFlags.Public))
            {
                if (property.GetMethod == null || !property.GetMethod.IsPublic || property.GetIndexParameters().Length != 0) throw new ArgumentException("Unsupported property");
                foreach (var attr in property.CustomAttributes)
                    if (attr.AttributeType.Namespace == "System.Text.Json.Serialization") throw new ArgumentException("Custom JSON mapping is unsupported");
                ValidateText(property.Name);
                result.Add(property.Name, JsonValue(property.GetValue(value), seen, depth + 1));
            }
            return result;
        }
        finally { if (!type.IsValueType) seen.Remove(value); }
    }
    static void ValidateText(string text)
    {
        for (int i = 0; i < text.Length; i++)
        {
            if (char.IsHighSurrogate(text[i]))
            {
                if (++i >= text.Length || !char.IsLowSurrogate(text[i])) throw new ArgumentException("Invalid UTF-16 string");
            }
            else if (char.IsLowSurrogate(text[i])) throw new ArgumentException("Invalid UTF-16 string");
        }
    }
    static string SafeErrorType(Exception error)
    {
        var name = error.GetType().Name;
        if (string.IsNullOrWhiteSpace(name) || name.Length > 128) return "Exception";
        foreach (var c in name) if (char.IsControl(c)) return "Exception";
        try { ValidateText(name); }
        catch (ArgumentException) { return "Exception"; }
        return name;
    }
    static void ValidateElement(JsonElement value)
    {
        if (value.ValueKind == JsonValueKind.Undefined) throw new ArgumentException("Undefined JSON value");
        if (value.ValueKind == JsonValueKind.Object)
        {
            var keys = new HashSet<string>();
            foreach (var property in value.EnumerateObject())
            {
                ValidateText(property.Name);
                if (!keys.Add(property.Name)) throw new ArgumentException("Duplicate JSON key");
                ValidateElement(property.Value);
            }
        }
        else if (value.ValueKind == JsonValueKind.Array)
            foreach (var item in value.EnumerateArray()) ValidateElement(item);
        else if (value.ValueKind == JsonValueKind.String) ValidateText(value.GetString()!);
    }
    sealed class ScopeState
    {
        readonly object gate = new();
        readonly string root = Id();
        int seq = 1, pending;
        bool closed;
        readonly bool active;
        object? error;
        public ScopeState(string name, Source source)
        {
            active = source.file != "" && source.line > 0 && source.func != "";
            if (!active) return;
            try { ValidateText(name); } catch (ArgumentException) { active = false; return; }
            Write(new { type = "event", id = root, trace_id = Run, scope_id = root, seq, name, kind = "scope", src = source });
        }
        // Do not include exception messages: callers may put secrets or multiline data in them.
        public void Fail(Exception e) { lock (gate) error ??= new { type = SafeErrorType(e) }; }
        public void Emit(string name, object? data) => Record(name, data, null);
        void Record(string name, object? data, string? parent)
        {
            lock (gate)
            {
                if (closed || !active) return;
                try
                {
                    ValidateText(name);
                    var payload = data == null ? (object?)null : JsonSerializer.SerializeToElement(JsonValue(data, new HashSet<object>(ReferenceEqualityComparer.Instance)));
                    if (payload is JsonElement element && element.ValueKind != JsonValueKind.Object) throw new ArgumentException("Event data must be an object or null");
                    var source = Src();
                    if (source.file == "" || source.line <= 0 || source.func == "") { Fail(new InvalidOperationException("Source unavailable")); return; }
                    if (parent == null) Write(new { type = "event", id = Id(), trace_id = Run, scope_id = root, seq = ++seq, name, kind = "emit", data = payload, src = source });
                    else Write(new { type = "event", id = Id(), trace_id = Run, scope_id = root, seq = ++seq, name, kind = "emit", parent_id = parent, data = payload, src = source });
                }
                catch (Exception e) { Fail(e); }
            }
        }
        public Spawned Spawn(string name)
        {
            lock (gate)
            {
                if (closed || !active) return new Spawned();
                var launch = Id(); var source = Src();
                if (source.file == "" || source.line <= 0 || source.func == "") { Fail(new InvalidOperationException("Source unavailable")); return new Spawned(); }
                try
                {
                    ValidateText(name);
                    Write(new { type = "event", id = launch, trace_id = Run, scope_id = root, seq = ++seq, name, kind = "spawn", src = source });
                }
                catch (Exception e) { Fail(e); throw; }
                pending++;
                var finished = false;
                return new Spawned { Id = launch, Emit = (eventName, data) => Record(eventName, data, launch), Finish = () => { lock (gate) { if (!finished && !closed) { finished = true; pending--; } } } };
            }
        }
        public void Close()
        {
            lock (gate)
            {
                if (closed || !active) return;
                closed = true;
                if (error == null) Write(new { type = "close", trace_id = Run, scope_id = root, complete = pending == 0, pending_async = pending });
                else Write(new { type = "close", trace_id = Run, scope_id = root, complete = false, pending_async = pending, err = error });
            }
        }
    }
}
