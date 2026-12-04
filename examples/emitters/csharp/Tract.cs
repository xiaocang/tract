// Minimal BCL-only tract-evidence/0.1 collector; copy this file into your project.
using System;
using System.Diagnostics;
using System.IO;
using System.Text.Json;

public static class Tract
{
    static readonly string File = Environment.GetEnvironmentVariable("TRACT_EVIDENCE") ?? "";
    static readonly string Run = File.Length == 0 ? "" : Guid.NewGuid().ToString("N");
    static int _seq;
    static readonly object Gate = new();
    static Tract()
    {
        if (File.Length == 0) return;
        System.IO.File.WriteAllText(File, "");
        Write(new { type="meta", spec="tract-evidence/0.1", run_id=Run, sdk="tract-csharp/0.1", ts=DateTimeOffset.UtcNow.ToUnixTimeMilliseconds() });
    }
    static string Id()
    {
        lock (Gate) return $"{Run}-{++_seq}";
    }
    // Reopen in append mode for each record so completed records are visible immediately.
    static void Write(object value)
    {
        if (File.Length == 0) return;
        lock (Gate) System.IO.File.AppendAllText(File, JsonSerializer.Serialize(value) + "\n");
    }
    // Stack frames provide call-site file, line and function without dependencies.
    static object Src(int skip)
    {
        var frame = new StackTrace(true).GetFrame(skip);
        var file = frame?.GetFileName() ?? "";
        if (file.Length > 0) file = Path.GetRelativePath(Environment.CurrentDirectory, file).Replace('\\', '/');
        return new { file, line=frame?.GetFileLineNumber() ?? 0, func=frame?.GetMethod()?.ToString() ?? "" };
    }
    /// <summary>A recorded launch: Emit writes work that names it as the parent.</summary>
    public sealed class Spawned
    {
        public string Id { get; init; } = "";
        public Action<string, object?> Emit { get; init; } = (_, _) => { };
        public Action Finish { get; init; } = () => { };
    }

    /// <summary>Record a scope and emit close even if the delegate throws.</summary>
    public static void Scope(string name, Action<Action<string, object?>> body) =>
        ScopeImpl(name, (emit, _) => body(emit), File.Length == 0 ? null : Src(2));

    /// <summary>
    /// Record a scope that may launch work finishing after the body returns. The close
    /// reports the work still outstanding, so a scope that leaves a spawn unfinished is
    /// never written as a reliable close.
    /// </summary>
    public static void AsyncScope(string name, Action<Action<string, object?>, Func<string, Spawned>> body) =>
        ScopeImpl(name, body, File.Length == 0 ? null : Src(2));

    static void ScopeImpl(string name, Action<Action<string, object?>, Func<string, Spawned>> body, object? source)
    {
        if (File.Length == 0)
        {
            body((_, _) => { }, _ => new Spawned());
            return;
        }
        var root = Id(); var seq = 1; var trace = Run; var gate = new object();
        var closed = false;
        var pending = 0;
        var broken = false;
        Write(new { type="event", id=root, trace_id=trace, scope_id=root, seq, name, kind="scope", src=source });
        // One lock orders every state change with its record, so the closed flag, the
        // outstanding count and the writes they describe can never interleave.
        Action<string, object?, string?> record = (eventName, data, parent) =>
        {
            lock (gate)
            {
                if (closed) return;
                try
                {
                    var payload = data == null ? (object?)null : JsonSerializer.SerializeToElement(data);
                    if (payload is JsonElement element && element.ValueKind != JsonValueKind.Object) throw new ArgumentException("event data must be an object or null", nameof(data));
                    if (parent == null)
                        Write(new { type="event", id=Id(), trace_id=trace, scope_id=root, seq=++seq, name=eventName, kind="emit", data = payload, src=Src(3) });
                    else
                        Write(new { type="event", id=Id(), trace_id=trace, scope_id=root, seq=++seq, name=eventName, kind="emit", parent_id=parent, data = payload, src=Src(3) });
                }
                catch { broken = true; throw; }
            }
        };
        var complete = false;
        try
        {
            body((eventName, data) =>
            {
                record(eventName, data, null);
            }, spawnName =>
            {
                string launch;
                lock (gate)
                {
                    if (closed) return new Spawned();
                    launch = Id();
                    try { Write(new { type="event", id=launch, trace_id=trace, scope_id=root, seq=++seq, name=spawnName, kind="spawn", src=Src(2) }); }
                    catch { broken = true; throw; }
                    pending++;
                }
                var finished = false;
                return new Spawned
                {
                    Id = launch,
                    // Work launched here names the launch record as its parent.
                    Emit = (eventName, data) =>
                    {
                        record(eventName, data, launch);
                    },
                    Finish = () =>
                    {
                        lock (gate)
                        {
                            if (finished || closed) return;
                            finished = true;
                            pending--;
                        }
                    },
                };
            });
            complete = true;
        }
        finally
        {
            lock (gate)
            {
                closed = true;
                Write(new { type="close", trace_id=trace, scope_id=root, complete = complete && !broken && pending == 0, pending_async = pending });
            }
        }
    }
}
