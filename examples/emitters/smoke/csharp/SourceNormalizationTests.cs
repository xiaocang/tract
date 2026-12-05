using System;
using System.Collections.Generic;
using System.IO;
using Xunit;

public class SourceNormalizationTests
{
    [Fact]
    public void AbsolutePathUnderTheRootBecomesRelativePosix()
    {
        Assert.Equal("src/App.cs", Tract.NormalizeSourcePath("/repo/app/src/App.cs", "/repo/app"));
        Assert.Equal("src/App.cs", Tract.NormalizeSourcePath("/repo/app/src/App.cs", "/repo/app/"));
    }

    [Fact]
    public void WindowsSeparatorsBecomeSlashes()
    {
        Assert.Equal("src/App.cs", Tract.NormalizeSourcePath("C:\\repo\\app\\src\\App.cs", "C:/repo/app"));
    }

    [Fact]
    public void AnOuterDirectoryNamedLikeTheRepositoryIsSkipped()
    {
        // The root is not a prefix here, so the last matching directory name decides:
        // "myapp/myapp/src/App.cs" is "src/App.cs", not "myapp/src/App.cs".
        Assert.Equal("src/App.cs", Tract.NormalizeSourcePath("/build/myapp/myapp/src/App.cs", "/tmp/myapp"));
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
}
