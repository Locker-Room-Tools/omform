namespace Fixture;

public static class Usage
{
    public static int Call() => Measurements.Measure(9, 4) + Unrelated.Measure(9, 4);
    public const string Name = "Measure"; // Measure
}
