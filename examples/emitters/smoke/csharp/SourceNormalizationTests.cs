using System;
using System.Collections.Generic;
using System.IO;
using Xunit;

[Collection("Emitter exclusive")]
public class SourceNormalizationTests
{
    [Fact]
    public void FindsRepositoryFromSourceOutsideCurrentDirectory()
    {
        var root = Path.Combine(Path.GetTempPath(), "tract-source-git-" + Guid.NewGuid().ToString("N"));
        var source = Path.Combine(root, "nested", "App.cs");
        var previousRoot = Environment.GetEnvironmentVariable("TRACT_SOURCE_ROOT");
        Directory.CreateDirectory(Path.GetDirectoryName(source)!);
        Directory.CreateDirectory(Path.Combine(root, ".git"));
        try
        {
            File.WriteAllText(source, "// test");
            Environment.SetEnvironmentVariable("TRACT_SOURCE_ROOT", null);
            Assert.Equal("nested/App.cs", Tract.NormalizeSourcePath(source));
            Assert.Equal("", Tract.NormalizeSourcePath(source, Path.GetTempPath() + "-not-the-root"));
        }
        finally { Environment.SetEnvironmentVariable("TRACT_SOURCE_ROOT", previousRoot); Directory.Delete(root, true); }
    }
    [Fact]
    public void ExistingFileUnderRootBecomesRelativePosix()
    {
        var root = Path.Combine(Path.GetTempPath(), "tract-source-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(Path.Combine(root, "src"));
        try
        {
            var source = Path.Combine(root, "src", "App.cs");
            File.WriteAllText(source, "// test");
            Assert.Equal("src/App.cs", Tract.NormalizeSourcePath(source, root));
            Assert.Equal("", Tract.NormalizeSourcePath(Path.Combine(root, "src", "Missing.cs"), root));
        }
        finally { Directory.Delete(root, true); }
    }

    [Fact]
    public void AFileInAnotherCheckoutWithTheSameNameIsRejected()
    {
        var root = Path.Combine(Path.GetTempPath(), "tract-source-" + Guid.NewGuid().ToString("N"));
        var checkout = Path.Combine(root, "a", "same");
        var outside = Path.Combine(root, "b", "same", "src", "App.cs");
        Directory.CreateDirectory(checkout);
        Directory.CreateDirectory(Path.GetDirectoryName(outside)!);
        try
        {
            File.WriteAllText(outside, "// test");
            Assert.Equal("", Tract.NormalizeSourcePath(outside, checkout));
        }
        finally { Directory.Delete(root, true); }
    }

    [Fact]
    public void AFileOutsideTheCheckoutReportsNoPath()
    {
        // A path that would climb out with ".." is not repository-relative, and a
        // hygiene gate rejects it, so nothing is written rather than a leak or a lie.
        Assert.Equal("", Tract.NormalizeSourcePath("/somewhere/else/App.cs", "/repo/app"));
        Assert.Equal("", Tract.NormalizeSourcePath("D:/build/App.cs", "/repo/app"));
        Assert.Equal("", Tract.NormalizeSourcePath("", "/repo/app"));
    }

    [Fact]
    public void AsyncStateMachineReportsTheOuterMethod()
    {
        Assert.Equal("Outer", Tract.NormalizeFunction("App.Service+<Outer>d__12.MoveNext"));
        Assert.Equal("Outer", Tract.NormalizeFunction("<Outer>d__3.MoveNext"));
        Assert.Equal("Save", Tract.NormalizeFunction("App.Repo+<Save>d__0.MoveNext"));
    }

    [Fact]
    public void AStateMachineWithoutAnOuterNameIsKeptVerbatim()
    {
        Assert.Equal("d__12.MoveNext", Tract.NormalizeFunction("d__12.MoveNext"));
        Assert.Equal("Tract.Scope", Tract.NormalizeFunction("Tract.Scope"));
    }

    [Fact]
    public void AObservationWithSeveralFieldsIsOneEvent()
    {
        var events = new List<(string Name, object? Data)>();
        Tract.Snapshot((name, data) => events.Add((name, data)), "settings.saved",
            ("before", 1), ("after", 2), ("changed", true));
        var single = Assert.Single(events);
        Assert.Equal("settings.saved", single.Name);
        var fields = Assert.IsType<Dictionary<string, object?>>(single.Data);
        Assert.Equal(3, fields.Count);
        Assert.Equal(2, fields["after"]);
    }
    [Fact]
    public void ResolvesAliasesAndRejectsLinksOutsideRoot()
    {
        if (OperatingSystem.IsWindows()) return;
        var temp = Path.Combine(Path.GetTempPath(), "tract-links-" + Guid.NewGuid().ToString("N"));
        var root = Path.Combine(temp, "root");
        var outside = Path.Combine(temp, "outside");
        var alias = Path.Combine(temp, "alias");
        Directory.CreateDirectory(root);
        Directory.CreateDirectory(outside);
        try
        {
            File.WriteAllText(Path.Combine(root, "inside.cs"), "inside");
            File.WriteAllText(Path.Combine(outside, "outside.cs"), "outside");
            Directory.CreateSymbolicLink(alias, root);
            Directory.CreateSymbolicLink(Path.Combine(root, "escape"), outside);
            Assert.Equal("inside.cs", Tract.NormalizeSourcePath(Path.Combine(root, "inside.cs"), alias));
            Assert.Equal("inside.cs", Tract.NormalizeSourcePath(Path.Combine(alias, "inside.cs"), root));
            Assert.Equal("", Tract.NormalizeSourcePath(Path.Combine(root, "escape", "outside.cs"), root));
            Assert.Equal("", Tract.NormalizeSourcePath(Path.Combine(root, "..", "outside", "outside.cs"), root));
        }
        finally { Directory.Delete(temp, true); }
    }
    [Fact]
    public void RejectsLiteralBackslashInUnixFileName()
    {
        if (OperatingSystem.IsWindows()) return;
        var root = Path.Combine(Path.GetTempPath(), "tract-backslash-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(root);
        try
        {
            var source = Path.Combine(root, "a\\b.cs");
            File.WriteAllText(source, "test");
            Assert.Equal("", Tract.NormalizeSourcePath(source, root));
        }
        finally { Directory.Delete(root, true); }
    }

}
