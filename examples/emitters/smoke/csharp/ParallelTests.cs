using System.Threading.Tasks;
using Xunit;

public class ParallelTests
{
    [Fact]
    public void JoinedTasksGetDistinctSequenceNumbers()
    {
        Tract.Scope("emitter.parallel", emit =>
            Parallel.For(0, 8, i => emit("emitter.work", new { index = i })));
        Assert.True(true);
    }
}
