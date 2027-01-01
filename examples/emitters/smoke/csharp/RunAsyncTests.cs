using System;
using System.IO;
using System.Linq;
using System.Text.Json;
using System.Threading.Tasks;
using Xunit;

public class RunAsyncTests
{
    static JsonElement[] Records() => File.ReadLines(Environment.GetEnvironmentVariable("TRACT_EVIDENCE")!)
        .Select(line => { using var doc = JsonDocument.Parse(line); return doc.RootElement.Clone(); }).ToArray();
    static JsonElement Close(string name)
    {
        var records = Records();
        var root = records.Single(r => r.TryGetProperty("name", out var n) && n.GetString() == name);
        return records.Single(r => r.TryGetProperty("type", out var t) && t.GetString() == "close" && r.GetProperty("scope_id").GetString() == root.GetProperty("id").GetString());
    }
    [Fact]
    public async Task WaitsForBodyBeforeClosing()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        var entered = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var release = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var run = Tract.RunAsync("runasync.wait", async emit => { entered.SetResult(); await release.Task; emit("runasync.after", new { ok = true }); });
        await entered.Task;
        try
        {
            var records = Records();
            var root = records.Single(r => r.TryGetProperty("name", out var n) && n.GetString() == "runasync.wait");
            var id = root.GetProperty("id").GetString();
            Assert.DoesNotContain(records, r => r.TryGetProperty("type", out var t) && t.GetString() == "close" && r.GetProperty("scope_id").GetString() == id);
        }
        finally { release.SetResult(); }
        await run;
        Assert.True(Close("runasync.wait").GetProperty("complete").GetBoolean());
    }
    [Fact]
    public async Task PreservesOriginalExceptionAndWritesSafeError()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        var expected = new InvalidOperationException("sensitive\nmessage");
        var actual = await Assert.ThrowsAsync<InvalidOperationException>(() => Tract.RunAsync("runasync.error", async emit => { emit("runasync.before", null); await Task.Yield(); throw expected; }));
        Assert.Same(expected, actual);
        var close = Close("runasync.error");
        Assert.False(close.GetProperty("complete").GetBoolean());
        Assert.Equal("InvalidOperationException", close.GetProperty("err").GetProperty("type").GetString());
        Assert.False(close.GetProperty("err").TryGetProperty("message", out _));
    }
    [Fact]
    public void InvalidPayloadDoesNotEscapeAndFailsClosed()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        var continued = false;
        Tract.Scope("runasync.bad", emit => { emit("bad", new { value = double.NaN }); continued = true; });
        Assert.True(continued);
        Assert.False(Close("runasync.bad").GetProperty("complete").GetBoolean());
        Assert.True(Close("runasync.bad").TryGetProperty("err", out _));
        Assert.DoesNotContain(Records(), r => r.TryGetProperty("name", out var n) && n.GetString() == "bad");
    }
    [Fact]
    public void RejectsAsyncVoidScopeBeforeInvokingIt()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        Action<Action<string, object?>> body = async _ => await Task.Yield();
        Assert.Throws<ArgumentException>(() => Tract.Scope("runasync.void", body));
    }
    [Fact]
    public void RejectsCyclesAndImplicitDateConversion()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        var cycle = new System.Collections.Generic.Dictionary<string, object?>();
        cycle["self"] = cycle;
        Tract.Scope("runasync.cycle", emit => emit("bad.cycle", cycle));
        Tract.Scope("runasync.date", emit => emit("bad.date", new { timestamp = DateTime.UtcNow }));
        Assert.False(Close("runasync.cycle").GetProperty("complete").GetBoolean());
        Assert.False(Close("runasync.date").GetProperty("complete").GetBoolean());
    }
    [Fact]
    public void PreservesNullFalseZeroAndNestedValues()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        Tract.Scope("runasync.values", emit => emit("values.native", new { n = (string?)null, b = false, z = 0, empty = "", number = 42, text = "42", nested = new { ok = true } }));
        var data = Records().Single(r => r.TryGetProperty("name", out var n) && n.GetString() == "values.native").GetProperty("data");
        Assert.Equal(JsonValueKind.Null, data.GetProperty("n").ValueKind);
        Assert.Equal(JsonValueKind.False, data.GetProperty("b").ValueKind);
        Assert.Equal(JsonValueKind.Number, data.GetProperty("z").ValueKind);
        Assert.Equal("", data.GetProperty("empty").GetString());
        Assert.Equal(42, data.GetProperty("number").GetInt32());
        Assert.Equal("42", data.GetProperty("text").GetString());
        Assert.True(data.GetProperty("nested").GetProperty("ok").GetBoolean());
        Assert.False(data.TryGetProperty("absent", out _));
    }

    [Fact]
    public async Task GenericRunAsyncReturnsTheBusinessResult()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        var result = await Tract.RunAsync("runasync.result", async emit => { await Task.Yield(); emit("result", new { value = 42 }); return 42; });
        Assert.Equal(42, result);
        Assert.True(Close("runasync.result").GetProperty("complete").GetBoolean());
    }

}
