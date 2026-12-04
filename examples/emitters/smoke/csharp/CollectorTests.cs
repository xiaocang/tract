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
}
