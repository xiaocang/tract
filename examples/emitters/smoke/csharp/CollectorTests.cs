using Xunit;

public class CollectorTests
{
    [Fact]
    public void RecordsEvidenceFromAnXunitTest()
    {
        Tract.Scope("emitter.smoke", emit => emit("emitter.done", new { ok = true }));
        Assert.True(true);
    }
}
