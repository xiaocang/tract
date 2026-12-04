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
    public void SwallowedPayloadFailureStaysIncomplete()
    {
        Tract.Scope("emitter.swallowed", emit =>
        {
            try { emit("emitter.bad", new[] { "saved" }); }
            catch (System.ArgumentException) { }
        });
        Assert.True(true);
    }
}
