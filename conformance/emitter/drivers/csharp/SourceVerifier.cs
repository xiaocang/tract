using System;
using System.Collections.Generic;
using System.IO;
using System.Text.Json;

// Assert the individual call sites, which the language-neutral TCK cannot infer.
internal static class SourceVerifier
{
    public static void Verify(string path)
    {
        var expected = new Dictionary<string, string>
        {
            ["tck03.start"] = "SourceScenario",
            ["tck03.nested"] = "Nested",
            ["tck03.async_done"] = "AsyncDone",
            ["tck03.done"] = "SourceScenario"
        };
        var observed = new HashSet<string>();
        foreach (var line in File.ReadLines(path))
        {
            using var document = JsonDocument.Parse(line);
            var record = document.RootElement;
            if (!record.TryGetProperty("name", out var nameElement)) continue;
            var name = nameElement.GetString();
            if (name == null || !expected.TryGetValue(name, out var function)) continue;
            var src = record.GetProperty("src");
            if (!observed.Add(name) || record.GetProperty("type").GetString() != "event" ||
                record.GetProperty("kind").GetString() != "emit" ||
                src.GetProperty("file").GetString() != "conformance/emitter/drivers/csharp/Program.cs" ||
                src.GetProperty("func").GetString() != function ||
                src.GetProperty("line").GetInt32() <= 0)
                throw new InvalidDataException("Incorrect C# source for " + name);
        }
        if (observed.Count != expected.Count) throw new InvalidDataException("Missing C# source events");
    }
}
