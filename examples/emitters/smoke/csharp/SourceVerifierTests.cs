using System;
using System.IO;
using System.Linq;
using System.Text.Json;
using Xunit;

public class SourceVerifierTests
{
    [Fact]
    public void RejectsAnIncorrectCaller()
    {
        var entries = new[]
        {
            ("tck03.start", "SourceScenario"), ("tck03.nested", "Nested"),
            ("tck03.async_done", "AsyncDone"), ("tck03.done", "SourceScenario")
        };
        var path = Path.Combine(Path.GetTempPath(), "tract-source-verifier-" + Guid.NewGuid().ToString("N"));
        try
        {
            string Row(string name, string function) => JsonSerializer.Serialize(new
            {
                type = "event", kind = "emit", name,
                src = new { file = "conformance/emitter/drivers/csharp/Program.cs", func = function, line = 1 }
            });
            File.WriteAllLines(path, entries.Select(e => Row(e.Item1, e.Item2)));
            SourceVerifier.Verify(path);
            File.WriteAllLines(path, entries.Select(e => Row(e.Item1, e.Item1 == "tck03.nested" ? "SourceScenario" : e.Item2)));
            Assert.Throws<InvalidDataException>(() => SourceVerifier.Verify(path));
        }
        finally { File.Delete(path); }
    }
}
