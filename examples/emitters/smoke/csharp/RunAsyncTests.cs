using System;
using System.IO;
using System.Linq;
using System.Text.Json;
using System.Threading.Tasks;
using Xunit;

[CollectionDefinition("Emitter exclusive", DisableParallelization = true)]
public class EmitterExclusiveCollection { }

[Collection("Emitter exclusive")]
public class RunAsyncTests
{
    public sealed class ExcessivelyLongExceptionNameForTestingSafeErrorTypeFallbackAndPreservingOriginalBusinessExceptionIdentityWhenTheNameExceedsTheRequiredLimitWithoutTruncatingUnicodeCharactersOrExposingSensitiveMessages : Exception { }

    [Fact]
    public void LongExceptionTypeUsesSafeFallbackAndPreservesExceptionIdentity()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        var expected = new ExcessivelyLongExceptionNameForTestingSafeErrorTypeFallbackAndPreservingOriginalBusinessExceptionIdentityWhenTheNameExceedsTheRequiredLimitWithoutTruncatingUnicodeCharactersOrExposingSensitiveMessages();
        Assert.True(expected.GetType().Name.Length > 128);
        var actual = Assert.Throws<ExcessivelyLongExceptionNameForTestingSafeErrorTypeFallbackAndPreservingOriginalBusinessExceptionIdentityWhenTheNameExceedsTheRequiredLimitWithoutTruncatingUnicodeCharactersOrExposingSensitiveMessages>(() => Tract.Scope("runasync.long-error", _ => throw expected));
        Assert.Same(expected, actual);
        var close = Close("runasync.long-error");
        Assert.False(close.GetProperty("complete").GetBoolean());
        var error = close.GetProperty("err");
        Assert.Equal("Exception", error.GetProperty("type").GetString());
        Assert.False(error.TryGetProperty("message", out _));
    }
    [System.Text.Json.Serialization.JsonConverter(typeof(ConvertedMapConverter))]
    public sealed class ConvertedMap : System.Collections.Generic.Dictionary<string, int> { }

    public sealed class ConvertedMapConverter : System.Text.Json.Serialization.JsonConverter<ConvertedMap>
    {
        public override ConvertedMap Read(ref Utf8JsonReader reader, Type typeToConvert, JsonSerializerOptions options) => throw new NotSupportedException();
        public override void Write(Utf8JsonWriter writer, ConvertedMap value, JsonSerializerOptions options) => writer.WriteStringValue("converted");
    }

    [Fact]
    public void RejectsCollectionWithCustomJsonConverter()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        var converted = new ConvertedMap { ["answer"] = 42 };
        Assert.Equal("\"converted\"", JsonSerializer.Serialize(converted));
        var continued = false;
        Tract.Scope("runasync.converted-map", emit => { emit("bad.converted-map", new { converted }); continued = true; });
        Assert.True(continued);
        Assert.False(Close("runasync.converted-map").GetProperty("complete").GetBoolean());
        Assert.True(Close("runasync.converted-map").TryGetProperty("err", out _));
        Assert.DoesNotContain(Records(), r => r.TryGetProperty("name", out var n) && n.GetString() == "bad.converted-map");
    }
    [Fact]
    public void RejectsRectangularArraysWithoutChangingBusinessFlow()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        var continued = false;
        Tract.Scope("runasync.matrix", emit => { emit("bad.matrix", new { matrix = new int[,] { { 1, 2 }, { 3, 4 } } }); continued = true; });
        Assert.True(continued);
        Assert.False(Close("runasync.matrix").GetProperty("complete").GetBoolean());
        Assert.True(Close("runasync.matrix").TryGetProperty("err", out _));
        Assert.DoesNotContain(Records(), r => r.TryGetProperty("name", out var n) && n.GetString() == "bad.matrix");
    }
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

    sealed class PrivateGetterData
    {
        public string Secret { private get; set; } = "private-value";
    }
    [Fact]
    public void RejectsInvalidStringsInValuesAndKeys()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        var invalid = "\ud800";
        Tract.Scope("runasync.invalid-value", emit => emit("invalid.value", new { text = invalid }));
        var map = new System.Collections.Generic.Dictionary<string, object?> { [invalid] = 1, ["\ufffd"] = 2 };
        Tract.Scope("runasync.invalid-key", emit => emit("invalid.key", map));
        Tract.Scope("runasync.valid-replacement", emit => emit("valid.replacement", new System.Collections.Generic.Dictionary<string, object?> { ["\ufffd"] = "\ufffd" }));
        foreach (var scope in new[] { "runasync.invalid-value", "runasync.invalid-key" })
        {
            var close = Close(scope);
            Assert.False(close.GetProperty("complete").GetBoolean());
            Assert.True(close.TryGetProperty("err", out _));
        }
        Assert.True(Close("runasync.valid-replacement").GetProperty("complete").GetBoolean());
        Assert.DoesNotContain(Records(), r => r.TryGetProperty("name", out var n) && (n.GetString() == "invalid.value" || n.GetString() == "invalid.key"));
    }
    [Fact]
    public void PreservesNestedGenericStringDictionary()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        dynamic inner = new System.Dynamic.ExpandoObject();
        inner.answer = 42;
        var sorted = new System.Collections.Generic.SortedDictionary<string, int> { ["count"] = 3 };
        Tract.Scope("runasync.generic-dictionary", emit => emit("generic.object", new { item = (object)inner, sorted }));
        var record = Records().Single(r => r.TryGetProperty("name", out var n) && n.GetString() == "generic.object");
        Assert.Equal(42, record.GetProperty("data").GetProperty("item").GetProperty("answer").GetInt32());
        Assert.Equal(3, record.GetProperty("data").GetProperty("sorted").GetProperty("count").GetInt32());
        Assert.True(Close("runasync.generic-dictionary").GetProperty("complete").GetBoolean());
    }
    [Fact]
    public void NeverReadsPrivateGetter()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        Tract.Scope("runasync.private-getter", emit => emit("private.getter", new PrivateGetterData()));
        Assert.False(Close("runasync.private-getter").GetProperty("complete").GetBoolean());
        Assert.DoesNotContain(Records(), r => r.TryGetProperty("name", out var n) && n.GetString() == "private.getter");
    }
    [Fact]
    public void SwallowedSpawnWriteFailureCannotCloseReliably()
    {
        var path = Environment.GetEnvironmentVariable("TRACT_EVIDENCE");
        if (string.IsNullOrEmpty(path)) return;
        var saved = path + ".saved-" + Guid.NewGuid().ToString("N");
        Tract.AsyncScope("runasync.spawn-io", (_, spawn) =>
        {
            File.Move(path, saved);
            try
            {
                Directory.CreateDirectory(path);
                Assert.ThrowsAny<Exception>(() => spawn("runasync.lost-spawn"));
            }
            finally
            {
                if (Directory.Exists(path)) Directory.Delete(path);
                File.Move(saved, path);
            }
        });
        var close = Close("runasync.spawn-io");
        Assert.False(close.GetProperty("complete").GetBoolean());
        Assert.True(close.TryGetProperty("err", out _));
        Assert.Equal(0, close.GetProperty("pending_async").GetInt32());
    }

    [Fact]
    public void RejectsInvalidUtf16InsideJsonElement()
    {
        if (string.IsNullOrEmpty(Environment.GetEnvironmentVariable("TRACT_EVIDENCE"))) return;
        using var value = JsonDocument.Parse("{\"text\":\"\\uD800\"}");
        using var key = JsonDocument.Parse("{\"\\uD800\":1}");
        Tract.Scope("runasync.element-value", emit => emit("bad.element-value", value.RootElement));
        Tract.Scope("runasync.element-key", emit => emit("bad.element-key", key.RootElement));
        Assert.False(Close("runasync.element-value").GetProperty("complete").GetBoolean());
        Assert.False(Close("runasync.element-key").GetProperty("complete").GetBoolean());
    }

}
