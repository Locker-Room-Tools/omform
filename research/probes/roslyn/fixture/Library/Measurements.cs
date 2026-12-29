namespace Fixture;

public static class Measurements
{
    public static int Measure(int minuend, int subtrahend) => minuend - subtrahend;
}

public static class Unrelated
{
    public static int Measure(int left, int right) => left + right;
}
