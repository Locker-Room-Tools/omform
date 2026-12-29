using System.Text;
using System.Text.Json;
using Microsoft.Build.Locator;
using Microsoft.CodeAnalysis.Rename;

const int wireVersion = 2;
const int frameLimit = 16 * 1024 * 1024;
var buffer = GC.AllocateUninitializedArray<byte>(frameLimit);
using var input = new BufferedStream(Console.OpenStandardInput());
using var output = Console.OpenStandardOutput();
var utf8 = new UTF8Encoding(false, true);

// Each worker handles one computation. The host cancels by terminating it.
int? id = null;
try
{
    var hello = ReadRequest(1, "hello");
    var solution = hello.GetProperty("solution").GetString();
    var selected = hello.TryGetProperty("operation", out var operation);
    var method = selected ? operation.GetString() : "rename";
    if (hello.GetProperty("version").GetInt32() != wireVersion || string.IsNullOrEmpty(solution))
        throw new ArgumentException();
    if (selected)
    {
        if (hello.GetPropertyCount() != 3 || method is not ("load" or "renameSolution") ||
            solution.Contains('\\') || solution.Split('/').Any(p => p is "" or "." or "..") ||
            Path.GetExtension(solution).ToLowerInvariant() is not (".sln" or ".slnx"))
            throw new ArgumentException();
    }
    else if (hello.GetPropertyCount() != 2 || solution != "Fixture.slnx")
        throw new ArgumentException();

    Send(new
    {
        version = wireVersion,
        engine = "roslyn",
        build = typeof(Renamer).Assembly.GetName().Version!.ToString(3),
        operations = new[] { method },
        cancel = false
    });

    var request = ReadRequest(2, method!);
    RenameRequest? rename = null;
    if (method == "load")
    {
        if (request.GetPropertyCount() != 0)
            throw new ArgumentException();
    }
    else
    {
        var file = request.GetProperty("file").GetString();
        var symbol = request.GetProperty("symbol").GetString();
        var digest = request.GetProperty("sha256").GetString();
        if (string.IsNullOrEmpty(file) || string.IsNullOrEmpty(symbol) ||
            digest is not { Length: 64 } || !digest.All(char.IsAsciiHexDigitLower))
            throw new ArgumentException();
        if (request.TryGetProperty("changes", out var changes))
        {
            if (request.GetPropertyCount() != 4 || changes.GetArrayLength() == 0)
                throw new ArgumentException();
            rename = new(file, symbol, digest, "", null,
                changes.EnumerateArray().Select(SignatureEdit.Parse).ToArray());
        }
        else
        {
            var name = request.GetProperty("newName").GetString();
            var hasParameter = request.TryGetProperty("parameter", out var value);
            var parameter = hasParameter ? value.GetString() : null;
            if (request.GetPropertyCount() != (hasParameter ? 5 : 4) || string.IsNullOrEmpty(name) ||
                hasParameter && string.IsNullOrEmpty(parameter))
                throw new ArgumentException();
            rename = new(file, symbol, digest, name, parameter, null);
        }
    }

    object result;
    try
    {
        if (selected)
        {
            Console.SetOut(Console.Error);
            var sdk = MSBuildLocator.RegisterDefaults();
            result = await SolutionLoader.LoadAsync(solution, sdk.MSBuildPath, rename);
        }
        else
            result = await Rename.FixtureAsync(rename!);
    }
    catch (Exception) when (selected)
    {
        result = new { status = "incomplete_project" };
    }
    catch (Exception)
    {
        return Error(-32603, "Internal error");
    }
    Send(result);
    return 0;
}
catch (JsonException)
{
    return Error(-32700, "Parse error");
}
catch (DecoderFallbackException)
{
    return Error(-32700, "Parse error");
}
catch (Exception ex) when (ex is KeyNotFoundException or InvalidOperationException or ArgumentException or FormatException)
{
    return Error(id == null ? -32600 : -32602, id == null ? "Invalid request" : "Invalid params");
}
catch (IOException)
{
    return 1;
}

JsonElement ReadRequest(int expected, string method)
{
    id = null;
    int length = 0;
    int b;
    while ((b = input.ReadByte()) != '\n')
    {
        if (b < 0 || length == buffer.Length)
            throw new JsonException();
        buffer[length++] = (byte)b;
    }
    var data = buffer.AsMemory(0, length);
    utf8.GetCharCount(data.Span);
    using var document = JsonDocument.Parse(data, new JsonDocumentOptions { AllowDuplicateProperties = false });
    var root = document.RootElement;
    if (root.GetPropertyCount() != 4 || root.GetProperty("jsonrpc").GetString() != "2.0" ||
        root.GetProperty("id").GetInt32() != expected)
        throw new InvalidOperationException();
    id = expected;
    if (root.GetProperty("method").GetString() != method)
    {
        Error(-32601, "Method not found");
        throw new IOException();
    }
    return root.GetProperty("params").Clone();
}

void Send(object result)
{
    using var frame = new MemoryStream(buffer);
    try
    {
        JsonSerializer.Serialize(frame, new { jsonrpc = "2.0", id, result });
    }
    catch (NotSupportedException)
    {
        throw new IOException("Worker reply exceeds the frame limit");
    }
    output.Write(buffer, 0, (int)frame.Position);
    output.WriteByte((byte)'\n');
    output.Flush();
}

int Error(int code, string message)
{
    Console.WriteLine(JsonSerializer.Serialize(new { jsonrpc = "2.0", id, error = new { code, message } }));
    return 1;
}
