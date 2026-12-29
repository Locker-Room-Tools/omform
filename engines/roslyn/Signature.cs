using System.Text.Json;
using Microsoft.CodeAnalysis;
using Microsoft.CodeAnalysis.CSharp;
using Microsoft.CodeAnalysis.CSharp.Syntax;
using Microsoft.CodeAnalysis.Operations;
using Microsoft.CodeAnalysis.Text;

internal sealed record SignatureEdit(string Name, string? To = null, int? Position = null,
    string? Type = null, string? Default = null, string? Argument = null, string? ReturnType = null, string[]? Set = null)
{
    public static SignatureEdit Parse(JsonElement edit)
    {
        static string Text(JsonElement value) =>
            value.GetString() is { Length: > 0 } text ? text : throw new ArgumentException();

        int count = edit.GetPropertyCount();
        if (count == 1 && edit.TryGetProperty("return_type", out var result))
            return new("", ReturnType: Text(result));
        if (count == 2 && edit.TryGetProperty("modifiers", out var modifiers))
            return new(Text(modifiers), Set: edit.GetProperty("set").EnumerateArray().Select(Text).ToArray());
        if (edit.TryGetProperty("add", out var add))
        {
            foreach (var field in edit.EnumerateObject())
                if (field.Name is not ("add" or "type" or "position" or "default" or "argument"))
                    throw new ArgumentException();
            int? at = edit.TryGetProperty("position", out var index) ? index.GetInt32() : null;
            if (at < 0)
                throw new ArgumentException();
            return new(Text(add), Position: at, Type: Text(edit.GetProperty("type")),
                Default: edit.TryGetProperty("default", out var value) ? Text(value) : null,
                Argument: edit.TryGetProperty("argument", out var argument) ? Text(argument) : null);
        }
        if (count == 1 && edit.TryGetProperty("remove", out var remove))
            return new(Text(remove));
        if (count == 2 && edit.TryGetProperty("rename", out var rename))
            return new(Text(rename), Text(edit.GetProperty("to")));
        if (count == 2 && edit.TryGetProperty("move", out var move) &&
            edit.GetProperty("position").TryGetInt32(out int position) && position >= 0)
            return new(Text(move), Position: position);
        throw new ArgumentException();
    }
}

internal static partial class Rename
{
    private sealed record Slot(int Original, string Name, SignatureEdit? Added = null, string? Modifier = null);

    private static async Task<(Dictionary<DocumentId, List<TextChange>>? Edits, string Reason)>
        ChangeSignatureAsync(Document document, MethodDeclarationSyntax method, IMethodSymbol symbol, SignatureEdit[] changes, List<Site> diagnostics)
    {
        const string conflict = "rename_conflict";
        var list = method.ParameterList;
        if (symbol.IsExtensionMethod || symbol.IsExtern || symbol.Parameters.Any(p => p.IsParams && !changes.Any(c => c.Set is not null)) ||
            list.Parameters.Any(p => p.AttributeLists.Count != 0 || p.Identifier.Text != p.Identifier.ValueText) ||
            HasNonWhitespaceTrivia(list))
            return (null, "unsupported");

        var originalSlots = symbol.Parameters.Select(p => new Slot(p.Ordinal, p.Name)).ToArray();
        var slots = originalSlots.ToList();
        string? resultType = null;
        foreach (var edit in changes)
        {
            if (edit.ReturnType is string type)
            {
                if (resultType is not null || symbol.ReturnsByRef || symbol.ReturnsByRefReadonly || symbol.IsAsync ||
                    method.DescendantNodes().OfType<YieldStatementSyntax>().Any() || HasNonWhitespaceTrivia(method.ReturnType))
                    return (null, "unsupported");
                var parsed = SyntaxFactory.ParseTypeName(type);
                if (parsed is RefTypeSyntax || parsed.ContainsDiagnostics || parsed.ContainsSkippedText ||
                    HasNonWhitespaceTrivia(parsed) || type != type.Trim() || type == method.ReturnType.ToString())
                    return (null, conflict);
                resultType = type;
                continue;
            }
            if (edit.Type is not null)
            {
                int at = edit.Position ?? slots.Count;
                if (!ValidName(edit.Name))
                    return (null, "invalid_name");
                if (at > slots.Count || slots.Any(s => s.Name == edit.Name) || !ValidAddition(edit))
                    return (null, conflict);
                slots.Insert(at, new Slot(-2, edit.Name, edit));
                continue;
            }
            int index = slots.FindIndex(s => s.Name == edit.Name);
            if (index < 0)
                return (null, "symbol_not_found");
            var slot = slots[index];
            if (edit.Set is { } set)
            {
                if (set.Length > 1 || set.Length == 1 && set[0] is not ("ref" or "out" or "in" or "params"))
                    return (null, "unsupported");
                slots[index] = slot with { Modifier = set.FirstOrDefault() ?? "" };
            }
            else if (edit.To is string name)
            {
                if (!ValidName(name))
                    return (null, "invalid_name");
                if (slots.Any(s => s.Name == name))
                    return (null, conflict);
                slots[index] = slot with { Name = name };
            }
            else
            {
                slots.RemoveAt(index);
                if (edit.Position is int position)
                {
                    if (position > slots.Count)
                        return (null, conflict);
                    slots.Insert(position, slot);
                }
            }
        }

        string Parameter(Slot slot)
        {
            var prefix = string.IsNullOrEmpty(slot.Modifier) ? "" : slot.Modifier + " ";
            if (slot.Added is { } add)
                return prefix + add.Type + " " + slot.Name + (add.Default is null ? "" : " = " + add.Default);
            var original = list.Parameters[slot.Original];
            if (slot.Modifier is not null)
                original = original.WithModifiers(default).WithoutLeadingTrivia();
            return prefix + original.WithIdentifier(SyntaxFactory.Identifier(slot.Name).WithTriviaFrom(original.Identifier)).ToString();
        }

        bool parameters = changes.Any(e => e.ReturnType is null);
        if (parameters && slots.SequenceEqual(originalSlots))
            return (null, conflict);
        var replacement = "(" + string.Join(", ", slots.Select(Parameter)) + ")";

        var before = document.Project.Solution;
        var declaration = new List<TextChange>();
        if (parameters)
            declaration.Add(new(list.Span, replacement));
        if (resultType is not null)
            declaration.Add(new(method.ReturnType.Span, resultType));
        var edits = new Dictionary<DocumentId, List<TextChange>> { [document.Id] = declaration };
        var calls = await FindSpansAsync(before, symbol, document.Id, method.Identifier.Span);
        if (calls is null)
            return (null, conflict);
        var bindings = new Dictionary<(DocumentId, int), IInvocationOperation>();
        foreach (var group in calls)
        {
            var model = (await before.GetDocument(group.Key)!.GetSemanticModelAsync())!;
            var root = await model.SyntaxTree.GetRootAsync();
            var updates = edits.GetValueOrDefault(group.Key) ?? [];
            foreach (var span in group)
            {
                if (group.Key == document.Id && span == method.Identifier.Span)
                    continue;
                var name = root.FindToken(span.Start).Parent;
                var call = name?.FirstAncestorOrSelf<InvocationExpressionSyntax>();
                if (call is null || !call.Expression.Span.Contains(span) ||
                    model.GetOperation(call) is not IInvocationOperation invocation ||
                    invocation.TargetMethod.OriginalDefinition.GetDocumentationCommentId() != symbol.GetDocumentationCommentId())
                    return (null, "unsupported");
                bindings.Add((group.Key, span.Start), invocation);
                if (!RewriteArguments(model, call.ArgumentList, slots, updates))
                    return (null, conflict);
            }
            if (updates.Count != 0)
                edits[group.Key] = updates;
        }

        // Recheck the body by symbol identity after binding. A new parameter name can capture a field.
        var modelBefore = (await document.GetSemanticModelAsync())!;
        foreach (var id in BodyNames(method))
        {
            if (modelBefore.GetSymbolInfo(id).Symbol is not IParameterSymbol p ||
                !SymbolEqualityComparer.Default.Equals(p.ContainingSymbol, symbol))
                continue;
            var slot = slots.Find(s => s.Original == p.Ordinal);
            if (slot is null)
                return (null, conflict);
            if (slot.Name != p.Name)
                edits[document.Id].Add(new(id.Span, slot.Name));
        }

        var after = before;
        foreach (var (id, updates) in edits)
        {
            updates.Sort((a, b) => a.Span.Start.CompareTo(b.Span.Start));
            for (int i = 1; i < updates.Count; i++)
                if (updates[i - 1].Span.End > updates[i].Span.Start || updates[i - 1].Span.Start == updates[i].Span.Start)
                    return (null, conflict);
            var text = await before.GetDocument(id)!.GetTextAsync();
            after = after.WithDocumentText(id, text.WithChanges(updates));
        }

        int Shift(DocumentId id, int start) => start + (edits.GetValueOrDefault(id)?
            .TakeWhile(e => e.Span.Start < start || e.Span.Start == start && e.Span.IsEmpty).Sum(e => e.NewText!.Length - e.Span.Length) ?? 0);

        var missing = slots.Where(s => s.Added is { Default: null, Argument: null }).ToArray();
        var missingSites = new HashSet<(DocumentId, int)>();
        if (resultType is not null || changes.Any(c => c.Type is not null))
        {
            if (!await CheckDiagnosticsAsync(before, after, Shift, bindings, missing, diagnostics, missingSites,
                resultType is null ? null : (document.Id, Shift(document.Id, method.Identifier.SpanStart))))
                return (null, conflict);
        }
        else if (!await CompilesAsync(after))
            return (null, conflict);

        var modelAfter = (await after.GetDocument(document.Id)!.GetSemanticModelAsync())!;
        var token = modelAfter.SyntaxTree.GetRoot().FindToken(Shift(document.Id, method.Identifier.SpanStart));
        if (token.Parent is not MethodDeclarationSyntax updated ||
            modelAfter.GetDeclaredSymbol(updated) is not IMethodSymbol next ||
            !next.Parameters.Select(p => p.Name).SequenceEqual(slots.Select(s => s.Name)))
            return (null, conflict);
        if (resultType is not null && (next.ReturnType.TypeKind == TypeKind.Error ||
            !await PreservesCallsAsync(before, after, Shift, symbol)))
            return (null, conflict);
        var rebound = await FindSpansAsync(after, next, document.Id, token.Span, missingSites);
        if (rebound is null || rebound.Count != calls.Count)
            return (null, conflict);
        foreach (var group in calls)
        {
            var expected = group.Select(s => new TextSpan(Shift(group.Key, s.Start), s.Length)).ToHashSet();
            if (!expected.SetEquals(rebound[group.Key]))
                return (null, conflict);
            var model = (await after.GetDocument(group.Key)!.GetSemanticModelAsync())!;
            var root = await model.SyntaxTree.GetRootAsync();
            foreach (var span in group)
            {
                if (!bindings.TryGetValue((group.Key, span.Start), out var prior))
                    continue;
                var name = root.FindToken(Shift(group.Key, span.Start)).Parent;
                var call = name?.FirstAncestorOrSelf<InvocationExpressionSyntax>();
                if (call is not null && missingSites.Contains((group.Key, Shift(group.Key, span.Start))))
                {
                    if (!VerifiedOmission(model, call, next, slots, prior))
                        return (null, conflict);
                    continue;
                }
                if (call is null || model.GetOperation(call) is not IInvocationOperation current ||
                    !SameBinding(prior, current, slots))
                    return (null, conflict);
            }
        }
        var body = BodyNames(updated).ToDictionary(n => n.SpanStart);
        foreach (var old in BodyNames(method))
        {
            if (!body.TryGetValue(Shift(document.Id, old.SpanStart), out var current))
                return (null, conflict);
            var a = modelBefore.GetSymbolInfo(old).Symbol as IParameterSymbol;
            var b = modelAfter.GetSymbolInfo(current).Symbol as IParameterSymbol;
            int original = a is not null && SymbolEqualityComparer.Default.Equals(a.ContainingSymbol, symbol) ? a.Ordinal : -1;
            int actual = b is not null && SymbolEqualityComparer.Default.Equals(b.ContainingSymbol, next) ? slots[b.Ordinal].Original : -1;
            if (original != actual)
                return (null, conflict);
        }
        return (edits, "");
    }

    private static bool SameBinding(IInvocationOperation before, IInvocationOperation after, List<Slot> slots)
    {
        // Removing a constant may change generic inference even when the same method still binds.
        static IEnumerable<string> TypeArguments(IInvocationOperation op) =>
            op.TargetMethod.TypeArguments.Select(t => t.ToDisplayString(SymbolDisplayFormat.FullyQualifiedFormat));
        if (!TypeArguments(before).SequenceEqual(TypeArguments(after)))
            return false;
        var retained = before.Arguments.Where(a => !a.IsImplicit)
            .Select(a => slots.FindIndex(s => s.Original == a.Parameter?.Ordinal)).Where(i => i >= 0);
        var expected = retained.Concat(slots.Select((s, i) => s.Added?.Argument is null ? -1 : i).Where(i => i >= 0));
        return expected.SequenceEqual(after.Arguments.Where(a => !a.IsImplicit).Select(a => a.Parameter?.Ordinal ?? -1));
    }

    private static IEnumerable<IdentifierNameSyntax> BodyNames(MethodDeclarationSyntax method) =>
        ((SyntaxNode?)method.Body ?? method.ExpressionBody)?.DescendantNodes().OfType<IdentifierNameSyntax>()
            .Where(n => n.Parent is not NameColonSyntax) ?? [];

    private static bool HasNonWhitespaceTrivia(SyntaxNode node) => node.DescendantTrivia().Any(t =>
        !t.IsKind(SyntaxKind.WhitespaceTrivia) && !t.IsKind(SyntaxKind.EndOfLineTrivia));

    private static bool RewriteArguments(SemanticModel model, ArgumentListSyntax list, List<Slot> slots,
        List<TextChange> edits)
    {
        var args = list.Arguments;
        int kept = 0;
        bool requireNames = false;
        int? removing = null;
        for (int i = 0; i < args.Count; i++)
        {
            var arg = args[i];
            if (model.GetOperation(arg) is not IArgumentOperation { Parameter: { } p } op)
                return false;
            int destination = slots.FindIndex(s => s.Original == p.Ordinal);
            if (destination < 0)
            {
                // A constant expression is droppable only if passing it runs no conversion code.
                if (!op.Value.ConstantValue.HasValue || op.InConversion.IsUserDefined ||
                    op.Value is IConversionOperation { OperatorMethod: not null } || p.RefKind != RefKind.None ||
                    HasNonWhitespaceTrivia(list))
                    return false;
                removing ??= i;
                continue;
            }
            if (removing is int first)
            {
                edits.Add(new(TextSpan.FromBounds(args[first].SpanStart, arg.SpanStart), ""));
                removing = null;
            }
            // C# requires names on all arguments following an out-of-position name.
            requireNames |= destination != kept;
            var slot = slots[destination];
            string name = slot.Name;
            string modifier = slot.Modifier switch
            {
                "ref" or "out" => slot.Modifier + " ",
                "in" when arg.RefKindKeyword.IsKind(SyntaxKind.InKeyword) => "in ",
                _ => ""
            };
            if (slot.Modifier is not null && arg.RefKindKeyword.Text != modifier.TrimEnd())
            {
                if (HasNonWhitespaceTrivia(arg))
                    return false;
                string prefix = (arg.NameColon is not null || requireNames ? name + ": " : "") + modifier;
                edits.Add(new(TextSpan.FromBounds(arg.SpanStart, arg.Expression.SpanStart), prefix));
            }
            else if (arg.NameColon is { } colon)
            {
                if (colon.Name.Identifier.ValueText != name)
                    edits.Add(new(colon.Name.Span, name));
            }
            else if (requireNames)
            {
                // Keep evaluation in source order. Name displaced arguments instead of moving expressions.
                edits.Add(new(new TextSpan(arg.SpanStart, 0), name + ": "));
            }
            kept++;
        }
        if (removing is int last)
        {
            int start = last == 0 ? args[0].SpanStart : args.GetSeparator(last - 1).SpanStart;
            edits.Add(new(TextSpan.FromBounds(start, args.Last().Span.End), ""));
        }
        var supplied = slots.Where(s => s.Added?.Argument is not null)
            .Select(s => s.Name + ": " + (s.Modifier is "ref" or "out" ? s.Modifier + " " : "") + s.Added!.Argument).ToList();
        if (supplied.Count != 0)
        {
            string suffix = (kept == 0 ? "" : ", ") + string.Join(", ", supplied);
            edits.Add(new(new TextSpan(list.CloseParenToken.SpanStart, 0), suffix));
        }
        return true;
    }
}
