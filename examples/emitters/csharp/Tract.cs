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
        return new
        {
            file = NormalizeSourcePath(frame?.GetFileName() ?? ""),
            line = frame?.GetFileLineNumber() ?? 0,
            func = NormalizeFunction(frame?.GetMethod()?.ToString() ?? ""),
        };
    }
    /// <summary>
    /// Turn a build-machine path into a repository-relative POSIX path, or "" when
    /// it cannot be made relative. An absolute path is never written to evidence:
    /// it leaks the machine layout and differs between the developer and CI.
    /// </summary>
    public static string NormalizeSourcePath(string path) => NormalizeSourcePath(path, null);
    /// <summary>
    /// As above, with an explicit checkout root. TRACT_SRC_ROOT is used when no root is
    /// given, because a test runner does not run at the checkout root.
    /// </summary>
    public static string NormalizeSourcePath(string path, string? repositoryRoot)
    {
        if (string.IsNullOrEmpty(path)) return "";
        var p = path.Replace('\\', '/');
        var root = (repositoryRoot
                    ?? Environment.GetEnvironmentVariable("TRACT_SRC_ROOT")
                    ?? RepositoryRootOf(path)
                    ?? Environment.CurrentDirectory ?? "").Replace('\\', '/').TrimEnd('/');
        if (root.Length > 0 && p.StartsWith(root + "/", StringComparison.Ordinal))
            return p.Substring(root.Length + 1);
        // The last matching directory name wins, so an outer directory called the same
        // as the repository cannot cut the path in the wrong place.
        if (root.Length > 0)
        {
            var name = root.Substring(root.LastIndexOf('/') + 1);
            if (name.Length > 0)
            {
                var marker = "/" + name + "/";
                var at = p.LastIndexOf(marker, StringComparison.Ordinal);
                if (at >= 0) return p.Substring(at + marker.Length);
            }
        }
        // Whatever is left describes a file outside the checkout. A path that climbs
        // out of the repository with ".." is not repository-relative either, and a
        // hygiene gate rejects it, so report nothing: an empty src.file is visible in
        // the record without claiming the file lives at a place it does not.
        return "";
    }
    /// <summary>
    /// The checkout a source file belongs to, found by walking up to the directory that
    /// holds .git. A test runner starts in an output directory, so the working directory
    /// is not the checkout and a path relative to it climbs out with "..".
    /// </summary>
    static string? RepositoryRootOf(string path)
    {
        string? dir;
        try { dir = Path.GetDirectoryName(Path.GetFullPath(path)); }
        catch { return null; }
        while (!string.IsNullOrEmpty(dir))
        {
            // .git is a directory in a normal clone and a file in a worktree or
            // submodule, so both shapes mark a checkout.
            // The collector shadows File with the evidence path, so these use System.IO.
            var marker = Path.Combine(dir, ".git");
            if (System.IO.Directory.Exists(marker) || System.IO.File.Exists(marker)) return dir;
            dir = Path.GetDirectoryName(dir);
        }
        return null;
    }
    /// <summary>
    /// Report the method a call came from, not the compiler's state machine. An async
    /// method appears as "&lt;Outer&gt;d__12.MoveNext"; the outer name is what a reader
    /// recognizes, and what stays stable when the compiler renumbers.
    /// </summary>
    public static string NormalizeFunction(string func)
    {
        if (string.IsNullOrEmpty(func)) return "";
        var lt = func.IndexOf('<');
        var gt = lt >= 0 ? func.IndexOf('>', lt + 1) : -1;
        if (lt >= 0 && gt > lt + 1)
        {
            var inner = func.Substring(lt + 1, gt - lt - 1);
            var stateMachine = inner.IndexOf("d__", StringComparison.Ordinal);
            if (stateMachine > 0) inner = inner.Substring(0, stateMachine);
            inner = inner.TrimEnd('.');
            if (inner.Length > 0) return inner;
        }
        // A bare "d__12.MoveNext" names nothing a reader can find, so it is kept as is.
        return func;
    }
    /// <summary>
    /// Write one event for one observation. Spreading the fields of a single event
    /// across several records makes the next reader reconstruct what happened from
    /// timestamps, so a snapshot is always a single emit.
    /// </summary>
    public static void Snapshot(Action<string, object?> emit, string eventName, params (string Key, object? Value)[] fields)
    {
        if (emit == null) throw new ArgumentNullException(nameof(emit));
        var data = new System.Collections.Generic.Dictionary<string, object?>(fields.Length);
        foreach (var field in fields) data[field.Key] = field.Value;
        emit(eventName, data);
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
