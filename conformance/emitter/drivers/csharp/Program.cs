using System;
using System.Collections.Generic;
using System.Runtime.ExceptionServices;
using System.Threading;
using System.Threading.Tasks;

internal static class Program
{
    static async Task<int> Main(string[] args)
    {
        if (args.Length != 2) return 3;
        var (scenario, variant) = (args[0], args[1]);
        switch (scenario)
        {
            case "01":
                if (variant == "business-error")
                {
                    var expected = new InvalidOperationException("business-error");
                    try { Tract.Scope("tck01.scope", _ => throw expected); }
                    catch (Exception e) { if (!ReferenceEquals(e, expected)) return 3; Console.WriteLine("TCK01-CALLBACK-OK"); return 0; }
                    return 3;
                }
                if (variant != "unset" && variant != "empty-env") return 3;
                Tract.Scope("tck01.scope", emit => { emit("tck01.done", new Poison()); Console.WriteLine("TCK01-CALLBACK-OK"); });
                break;
            case "02":
                if (variant != "first" && variant != "second") return 3;
                Tract.Scope("tck02.scope", emit => emit("tck02.marker", new { which = variant == "first" ? "A" : "B" }));
                break;
            case "03":
                if (variant != "nested" && variant != "git-root" && variant != "git-root-outside-cwd" && variant != "root-outside") return 3;
                await SourceScenario();
                if (variant != "root-outside") SourceVerifier.Verify(Environment.GetEnvironmentVariable("TRACT_EVIDENCE")!);
                break;
            case "04":
                if (variant != "sentinel") return 3;
                var sentinel = new InvalidOperationException("TCK04-SENTINEL-TCK04-SENTINEL-7f3a9c");
                try { await Tract.RunAsync("tck04.scope", async emit => { emit("tck04.before", new { phase = "before" }); await Task.Yield(); throw sentinel; }); }
                catch (Exception e)
                {
                    if (!ReferenceEquals(e, sentinel)) { Console.Error.WriteLine("TCK04-SENTINEL-REPLACED"); return 3; }
                    ExceptionDispatchInfo.Capture(e).Throw();
                }
                return 3;
            case "05":
                if (variant != "values" && variant != "missing" && variant != "coerced" && variant != "unsupported") return 3;
                Tract.Scope("tck05.scope", emit =>
                {
                    var data = new Dictionary<string, object?> { ["null_field"] = null, ["zero"] = 0, ["false_field"] = false, ["empty"] = "", ["num"] = 42, ["num_str"] = "42", ["nested"] = new { a = 1, b = new object?[] { true, null, "x" } }, ["extra"] = "kept" };
                    if (variant == "missing") data.Remove("null_field");
                    if (variant == "coerced") data["num"] = "42";
                    if (variant == "unsupported") data["bad"] = double.NaN;
                    emit("tck05.values", data);
                    if (variant == "unsupported") emit("tck05.after", new { continued = true });
                });
                break;
            case "06":
                if (variant != "concurrent") return 3;
                var barrier = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
                var count = 0;
                async Task Worker(int i) => await Tract.RunAsync("tck06.scope", async emit =>
                {
                    emit("tck06.tag", new { tag = i });
                    if (Interlocked.Increment(ref count) == 4) barrier.SetResult();
                    await barrier.Task;
                    emit("tck06.mid", new { tag = i });
                    await Task.Yield();
                    emit("tck06.done", new { tag = i });
                });
                await Task.WhenAll(Worker(1), Worker(2), Worker(3), Worker(4));
                break;
            case "07":
                if (variant != "finished" && variant != "pending") return 3;
                var release = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
                var started = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
                Task? late = null;
                await Tract.RunAsync("tck07.scope", async (emit, spawn) =>
                {
                    var first = spawn("tck07.spawn");
                    first.Emit("tck07.work.done", new { n = 1 });
                    first.Finish();
                    if (variant == "pending")
                    {
                        var second = spawn("tck07.spawn");
                        late = Task.Run(async () => { started.SetResult(); await release.Task; second.Emit("tck07.work.done", new { n = 2 }); second.Finish(); });
                        await started.Task;
                    }
                });
                release.SetResult();
                if (late != null) await late;
                break;
            case "08":
                int[] samples = variant switch { "bounded" => new[] { 1, -2, 0, 2 }, "over-positive" => new[] { 3, 1 }, "over-negative" => new[] { -3, 1 }, "zero-sample" => Array.Empty<int>(), _ => throw new ArgumentException("Unknown variant") };
                Tract.Scope("tck08.scope", emit => { foreach (var delta in samples) emit("tck08.frame", new { delta }); });
                break;
            default: return 3;
        }
        return 0;
    }
    sealed class Poison { public string Value => throw new InvalidOperationException("Must not serialize"); }
    static async Task SourceScenario() => await Tract.RunAsync("tck03.scope", async emit =>
    {
        emit("tck03.start", new { step = 1 });
        Nested(emit);
        await AsyncDone(emit);
        emit("tck03.done", new { ok = true });
    });
    static void Nested(Action<string, object?> emit) => emit("tck03.nested", new { step = 2 });
    static async Task AsyncDone(Action<string, object?> emit) { await Task.Yield(); emit("tck03.async_done", new { step = 3 }); }
}
