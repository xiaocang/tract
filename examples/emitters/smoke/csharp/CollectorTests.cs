using Xunit;

public class CollectorTests
{
    [Fact]
    public void RecordsEvidenceFromAnXunitTest()
    {
        Tract.Scope("emitter.smoke", emit =>
        {
            emit("emitter.done", new { ok = true });
            emit("emitter.empty", new { });
        });
        Assert.True(true);
    }

    [Fact]
    public void ExceptionClosesScope()
    {
        var error = Assert.Throws<System.InvalidOperationException>(() =>
            Tract.Scope("emitter.exception", emit =>
            {
                emit("emitter.before_exception", null);
                throw new System.InvalidOperationException("expected exception");
            }));
        Assert.Equal("expected exception", error.Message);
    }

    [Fact]
    public void SwallowedPayloadFailureStaysIncomplete()
    {
        Tract.Scope("emitter.swallowed", emit =>
        {
            try { emit("emitter.bad", new[] { "saved" }); }
            catch (System.ArgumentException) { }
        });
        Assert.True(true);
    }

    [Fact]
    public void SnapshotWritesOneRecordWithEveryField()
    {
        Tract.Scope("emitter.snapshot", emit =>
        {
            Tract.Snapshot(emit, "emitter.settings_saved", ("before", 1), ("after", 2), ("changed", true));
        });
        // Without TRACT_EVIDENCE the collector is a no-op, which the no-evidence
        // suite asserts separately, so there is nothing to read here.
        var path = System.Environment.GetEnvironmentVariable("TRACT_EVIDENCE");
        if (string.IsNullOrEmpty(path)) return;
        var matches = new System.Collections.Generic.List<string>();
        foreach (var line in System.IO.File.ReadLines(path))
        {
            if (line.Contains("emitter.settings_saved")) matches.Add(line);
        }
        var record = Assert.Single(matches);
        // The emitted path must satisfy a repository-relative hygiene gate: no "..",
        // no leading slash, no backslash. A gate rejects those, so a collector that
        // writes them cannot be used with --src-hygiene.
        Assert.DoesNotContain("../", record);
        var source = System.Text.Json.JsonDocument.Parse(record).RootElement.GetProperty("src").GetProperty("file").GetString();
        Assert.False(source!.StartsWith("/"), source);
        Assert.DoesNotContain("\\", source);
        Assert.Contains("\"before\":1", record);
        Assert.Contains("\"after\":2", record);
        Assert.Contains("\"changed\":true", record);
    }
}
