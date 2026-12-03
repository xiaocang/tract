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
    /// <summary>Record a scope and emit close even if the delegate throws.</summary>
    public static void Scope(string name, Action<Action<string, object?>> body)
    {
        if (File.Length == 0)
        {
            body((_, _) => {});
            return;
        }
        var root = Id(); var seq = 1; var trace = Run; var gate = new object();
        Write(new { type="event", id=root, trace_id=trace, scope_id=root, seq, name, kind="scope", src=Src(2) });
        var complete = false;
        var broken = false;
        try
        {
            body((eventName, data) =>
            {
                try
                {
                    var payload = data == null ? (object?)null : JsonSerializer.SerializeToElement(data);
                    if (payload is JsonElement element && element.ValueKind != JsonValueKind.Object) throw new ArgumentException("event data must be an object or null", nameof(data));
                    lock (gate) Write(new { type="event", id=Id(), trace_id=trace, scope_id=root, seq=++seq, name=eventName, kind="emit", data = payload, src=Src(2) });
                }
                catch { broken = true; throw; }
            });
            complete = true;
        }
        finally { Write(new { type="close", trace_id=trace, scope_id=root, complete = complete && !broken, pending_async=0 }); }
    }
}
