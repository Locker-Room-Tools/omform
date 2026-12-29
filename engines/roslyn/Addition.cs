using System.Globalization;
using Microsoft.CodeAnalysis;
using Microsoft.CodeAnalysis.CSharp;
using Microsoft.CodeAnalysis.CSharp.Syntax;
using Microsoft.CodeAnalysis.Operations;

internal static partial class Rename
{
    private sealed record Site(string path, string code, string message, int line, int column);

    private static bool ValidName(string name) =>
        SyntaxFacts.IsValidIdentifier(name) && SyntaxFacts.GetKeywordKind(name) == SyntaxKind.None;

    private static bool ValidAddition(SignatureEdit edit)
    {
        static bool Valid(SyntaxNode node) => !node.ContainsDiagnostics && !node.ContainsSkippedText &&
            !HasNonWhitespaceTrivia(node);
        var type = SyntaxFactory.ParseTypeName(edit.Type!);
        return type is not RefTypeSyntax && Valid(type) &&
            (edit.Default is null || Valid(SyntaxFactory.ParseExpression(edit.Default))) &&
            (edit.Argument is null || Valid(SyntaxFactory.ParseExpression(edit.Argument)));
    }

    private static async Task<bool> CheckDiagnosticsAsync(Solution before, Solution after,
        Func<DocumentId, int, int> shift, Dictionary<(DocumentId, int), IInvocationOperation> bindings,
        Slot[] missing, List<Site> diagnostics, HashSet<(DocumentId, int)> missingSites,
        (DocumentId Id, int Identifier)? result)
    {
        var calls = bindings.Keys.ToDictionary(k => (k.Item1, shift(k.Item1, k.Item2)), k => k.Item2);
        bool safe = true;
        foreach (var project in before.Projects)
        {
            var original = await project.GetCompilationAsync();
            var updated = await after.GetProject(project.Id)!.GetCompilationAsync();
            if (original is null || updated is null)
                return false;
            var baseline = new HashSet<(DocumentId, int, string, string)>();
            foreach (var d in original.GetDiagnostics().Where(d => d.Severity == DiagnosticSeverity.Error))
            {
                if (before.GetDocument(d.Location.SourceTree) is not { } doc)
                    return false;
                baseline.Add((doc.Id, shift(doc.Id, d.Location.SourceSpan.Start), d.Id, d.GetMessage(CultureInfo.InvariantCulture)));
            }
            foreach (var d in updated.GetDiagnostics().Where(d => d.Severity == DiagnosticSeverity.Error))
            {
                if (after.GetDocument(d.Location.SourceTree) is not { } doc || doc.FilePath is null)
                    return false;
                int start = d.Location.SourceSpan.Start;
                string message = d.GetMessage(CultureInfo.InvariantCulture);
                if (baseline.Remove((doc.Id, start, d.Id, message)))
                    continue;
                var position = d.Location.GetLineSpan().StartLinePosition;
                var omitted = missing.FirstOrDefault(s => message.Contains("'" + s.Name + "'", StringComparison.Ordinal));
                if (d.Id == "CS7036" && omitted is not null && calls.ContainsKey((doc.Id, start)))
                {
                    missingSites.Add((doc.Id, start));
                    message = $"Missing argument for '{omitted.Name}'";
                }
                else if (result is { } target && d.Id is "CS0029" or "CS0266" &&
                    IsResultConversion(doc.Id, d, target, calls))
                {
                    message = "Cannot implicitly convert the changed return value";
                }
                else
                {
                    // A rejected caller expression does not exist in the user's source.
                    var node = d.Location.SourceTree!.GetRoot().FindToken(start).Parent;
                    foreach (var call in node!.AncestorsAndSelf().OfType<InvocationExpressionSyntax>())
                    {
                        var name = call.Expression switch
                        {
                            MemberAccessExpressionSyntax m => m.Name,
                            MemberBindingExpressionSyntax b => b.Name,
                            SimpleNameSyntax n => n,
                            _ => null
                        };
                        if (name is null || !calls.TryGetValue((doc.Id, name.SpanStart), out var offset))
                            continue;
                        var source = await before.GetDocument(doc.Id)!.GetTextAsync();
                        position = source.Lines.GetLinePosition(offset);
                        break;
                    }
                    safe = false;
                    message = result is null ? "The added parameter or argument does not bind" : "The requested signature does not bind";
                }
                diagnostics.Add(new(Path.GetRelativePath(Environment.CurrentDirectory, doc.FilePath),
                    d.Id, message, position.Line + 1, position.Character + 1));
            }
        }
        // A successful binding instead of a missing argument can mean overload capture.
        return safe && (missing.Length == 0 || missingSites.Count == calls.Count);
    }

    private static bool VerifiedOmission(SemanticModel model, InvocationExpressionSyntax call, IMethodSymbol target,
        List<Slot> slots, IInvocationOperation prior)
    {
        var info = model.GetSymbolInfo(call);
        if (info.Symbol is not null || info.CandidateReason != CandidateReason.OverloadResolutionFailure ||
            info.CandidateSymbols.Length != 1 || info.CandidateSymbols[0] is not IMethodSymbol candidate ||
            candidate.OriginalDefinition.GetDocumentationCommentId() != target.GetDocumentationCommentId())
            return false;

        // Invalid invocations lack a normal IArgumentOperation map. Recheck retained ordinals explicitly.
        var expected = prior.Arguments.Where(a => !a.IsImplicit)
            .Select(a => slots.FindIndex(s => s.Original == a.Parameter?.Ordinal)).Where(i => i >= 0)
            .Concat(slots.Select((s, i) => s.Added?.Argument is null ? -1 : i).Where(i => i >= 0)).ToArray();
        var args = call.ArgumentList.Arguments;
        if (args.Count != expected.Length || candidate.Parameters.Length != slots.Count)
            return false;
        for (int i = 0; i < args.Count; i++)
        {
            var arg = args[i];
            int ordinal = arg.NameColon is null ? i : slots.FindIndex(s => s.Name == arg.NameColon.Name.Identifier.ValueText);
            if (ordinal != expected[i] || !model.ClassifyConversion(arg.Expression, candidate.Parameters[ordinal].Type).IsImplicit)
                return false;
        }
        return true;
    }
}
