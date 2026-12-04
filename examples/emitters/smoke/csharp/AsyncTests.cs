using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Text.Json;
using System.Threading;
using Xunit;

// Spawn, parent_id and outstanding-work accounting for the C# collector.
public class AsyncTests
{
    [Fact]
    public void RecordsApplicationCallSites()
    {
        Tract.Scope("source.sync", emit => emit("source.sync.emit", null));
        Tract.AsyncScope("source.async", (emit, spawn) =>
        {
            emit("source.async.emit", null);
            var work = spawn("source.spawn");
            work.Emit("source.spawn.emit", null);
            work.Finish();
        });
        var names = new[] { "source.sync", "source.sync.emit", "source.async", "source.async.emit", "source.spawn", "source.spawn.emit" };
        var records = ReadEvidence();
        foreach (var name in names)
        {
            var record = records.Single(r => r.TryGetProperty("name", out var value) && value.GetString() == name);
            var source = record.GetProperty("src");
            Assert.EndsWith("AsyncTests.cs", source.GetProperty("file").GetString());
            Assert.True(source.GetProperty("line").GetInt32() > 0);
        }
    }

    static List<JsonElement> ReadEvidence()
    {
        var path = Environment.GetEnvironmentVariable("TRACT_EVIDENCE")
            ?? throw new InvalidOperationException("TRACT_EVIDENCE is not set");
        var records = new List<JsonElement>();
        foreach (var line in File.ReadLines(path))
        {
            if (line.Length == 0) continue;
            using var doc = JsonDocument.Parse(line);
            records.Add(doc.RootElement.Clone());
        }
        return records;
    }

    static JsonElement Root(List<JsonElement> records, string name) =>
        records.Single(r => r.GetProperty("type").GetString() == "event"
            && r.GetProperty("kind").GetString() == "scope"
            && r.GetProperty("name").GetString() == name);

    static JsonElement Close(List<JsonElement> records, string scopeId) =>
        records.Single(r => r.GetProperty("type").GetString() == "close"
            && r.GetProperty("scope_id").GetString() == scopeId);

    static JsonElement Named(List<JsonElement> records, string scopeId, string name) =>
        records.Single(r => r.GetProperty("type").GetString() == "event"
            && r.GetProperty("scope_id").GetString() == scopeId
            && r.GetProperty("name").GetString() == name);

    [Fact]
    public void LinksSpawnToItsWorkAndClosesReliably()
    {
        Tract.AsyncScope("async.finished", (emit, spawn) =>
        {
            emit("async.request", new { ok = true });
            var work = spawn("async.work");
            Assert.False(string.IsNullOrEmpty(work.Id));
            work.Emit("async.work.done", new { ok = true });
            work.Finish();
        });

        var records = ReadEvidence();
        var root = Root(records, "async.finished");
        var rootId = root.GetProperty("id").GetString()!;
        var launch = Named(records, rootId, "async.work");
        Assert.Equal("spawn", launch.GetProperty("kind").GetString());
        var target = Named(records, rootId, "async.work.done");
        Assert.Equal(launch.GetProperty("id").GetString(), target.GetProperty("parent_id").GetString());
        var close = Close(records, rootId);
        Assert.True(close.GetProperty("complete").GetBoolean());
        Assert.Equal(0, close.GetProperty("pending_async").GetInt32());
    }

    [Fact]
    public void UnfinishedWorkIsNotACompleteClose()
    {
        Tract.AsyncScope("async.orphan", (_, spawn) =>
        {
            var work = spawn("async.work");
            work.Emit("async.work.done", new { ok = true });
            // no Finish(): the work is still outstanding when the scope ends
        });

        var records = ReadEvidence();
        var root = Root(records, "async.orphan");
        var close = Close(records, root.GetProperty("id").GetString()!);
        Assert.False(close.GetProperty("complete").GetBoolean());
        Assert.Equal(1, close.GetProperty("pending_async").GetInt32());
    }

    [Fact]
    public void LateFinishWritesNothingAfterTheClose()
    {
        Tract.Spawned? work = null;
        Tract.AsyncScope("async.late-finish", (_, spawn) => { work = spawn("async.work"); });
        var records = ReadEvidence();
        var rootId = Root(records, "async.late-finish").GetProperty("id").GetString();
        var before = records.Count(r => r.TryGetProperty("scope_id", out var id) && id.GetString() == rootId);

        work!.Finish();
        work.Finish();

        Assert.Equal(before, ReadEvidence().Count(r => r.TryGetProperty("scope_id", out var id) && id.GetString() == rootId));
    }
}

// The lock ordering tests below force the two interleavings that a plain
// "check the flag, then write" implementation would let through.
public class AsyncLockOrderTests
{
    // Only the public Value property is serialized; the gates stay private so the
    // payload stays plain data.
    sealed class BlockingData
    {
        readonly ManualResetEventSlim entered = new(false);
        readonly ManualResetEventSlim release = new(false);
        public bool WaitEntered(TimeSpan timeout) => entered.Wait(timeout);
        public void Release() => release.Set();
        public int Value
        {
            get { entered.Set(); release.Wait(TimeSpan.FromSeconds(5)); return 1; }
        }
    }

    static string? Str(JsonElement record, string name) =>
        record.TryGetProperty(name, out var value) && value.ValueKind == JsonValueKind.String ? value.GetString() : null;

    static List<JsonElement> Read()
    {
        var path = Environment.GetEnvironmentVariable("TRACT_EVIDENCE")
            ?? throw new InvalidOperationException("TRACT_EVIDENCE is not set");
        var records = new List<JsonElement>();
        foreach (var line in File.ReadLines(path))
        {
            if (line.Length == 0) continue;
            using var doc = JsonDocument.Parse(line);
            records.Add(doc.RootElement.Clone());
        }
        return records;
    }

    static string RootId(List<JsonElement> records, string name) =>
        records.Single(r => Str(r, "kind") == "scope" && Str(r, "name") == name).GetProperty("id").GetString()!;

    static JsonElement CloseOf(List<JsonElement> records, string scopeId) =>
        records.Single(r => Str(r, "type") == "close" && Str(r, "scope_id") == scopeId);

    [Fact]
    public void AnEventHoldingTheLockIsWrittenBeforeTheClose()
    {
        var data = new BlockingData();
        Thread? writer = null;
        Tract.AsyncScope("async.race-writer-wins", (_, spawn) =>
        {
            var work = spawn("async.work");
            writer = new Thread(() =>
            {
                work.Emit("async.slow", data);
                work.Finish();
            });
            writer.Start();
            Assert.True(data.WaitEntered(TimeSpan.FromSeconds(5)), "the writer never reached the payload it was meant to stall");
            data.Release();
        });
        writer!.Join();

        var records = Read();
        var rootId = RootId(records, "async.race-writer-wins");
        var eventIndex = records.FindIndex(r => Str(r, "type") == "event"
            && Str(r, "scope_id") == rootId && Str(r, "name") == "async.slow");
        var closeIndex = records.FindIndex(r => Str(r, "type") == "close" && Str(r, "scope_id") == rootId);
        Assert.True(eventIndex >= 0 && closeIndex > eventIndex);
        var close = records[closeIndex];
        var pending = close.GetProperty("pending_async").GetInt32();
        Assert.InRange(pending, 0, 1);
        Assert.Equal(pending == 0, close.GetProperty("complete").GetBoolean());
    }

    [Fact]
    public void AnEventAfterTheCloseIsDropped()
    {
        Tract.Spawned? work = null;
        Tract.AsyncScope("async.race-close-wins", (_, spawn) =>
        {
            work = spawn("async.work");
            work.Finish();
        });

        var writer = new Thread(() => work!.Emit("async.slow", new { ok = true }));
        writer.Start();
        writer.Join();

        var records = Read();
        var rootId = RootId(records, "async.race-close-wins");
        Assert.DoesNotContain(records, r => Str(r, "type") == "event" && Str(r, "scope_id") == rootId && Str(r, "name") == "async.slow");
    }

    [Fact]
    public void ConcurrentFinishAfterTheCloseKeepsTheCountNonNegative()
    {
        Tract.Spawned? work = null;
        Tract.AsyncScope("async.race-finish", (_, spawn) => { work = spawn("async.work"); });

        var threads = Enumerable.Range(0, 8).Select(_ => new Thread(() => work!.Finish())).ToList();
        threads.ForEach(t => t.Start());
        threads.ForEach(t => t.Join());

        var records = Read();
        var close = CloseOf(records, RootId(records, "async.race-finish"));
        Assert.Equal(1, close.GetProperty("pending_async").GetInt32());
        Assert.False(close.GetProperty("complete").GetBoolean());
    }
}
