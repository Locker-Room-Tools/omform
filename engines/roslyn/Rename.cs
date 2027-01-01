using System.Reflection;
using System.Security.Cryptography;
using System.Text;
using Microsoft.CodeAnalysis;
using Microsoft.CodeAnalysis.CodeActions;
using Microsoft.CodeAnalysis.CSharp;
using Microsoft.CodeAnalysis.CSharp.Syntax;
using Microsoft.CodeAnalysis.FindSymbols;
using Microsoft.CodeAnalysis.Rename;
using Microsoft.CodeAnalysis.Text;

internal sealed record RenameRequest(string File, string Symbol, string Sha256, string NewName, string? Parameter, SignatureEdit[]? Changes);

internal static partial class Rename
{
    private const string Library = "Library/Library.csproj";
    private const string Consumer = "Consumer/Consumer.csproj";
    private static readonly string[] LibrarySources = ["Library/Measurements.cs"];
    private static readonly string[] ConsumerSources = ["Consumer/Other.cs", "Consumer/Usage.cs"];
    private static readonly UTF8Encoding Utf8 = new(false, true);
    private static readonly string? FixtureReferenceHash = typeof(Rename).Assembly
        .GetCustomAttributes<AssemblyMetadataAttribute>()
        .SingleOrDefault(attribute => attribute.Key == "FixtureReferenceSha256")?.Value;
    private static readonly Dictionary<string, string> FixedInputs = new(StringComparer.Ordinal)
    {
        ["Fixture.slnx"] = "58dc6454e00a6cb29b635ea04fa8d6659f7352f778cebbab9fda82f92a88db17",
        [Consumer] = "37138773f8d314c45a65050a2622499518ccf76cc213d9d649063e0dcb9935fd",
        [Library] = "e2c08643e21eba9123e4b319840fec508efc44b473a7cab491d6188e5f6905ca",
    };

    public static async Task<object> FixtureAsync(RenameRequest request)
    {
        var file = request.File;
        var root = Environment.CurrentDirectory;
        var sourcePaths = ConsumerSources.Concat(LibrarySources).ToArray();
        if (!sourcePaths.Contains(file, StringComparer.Ordinal))
            return Unsupported("symbol_not_found");

        var inputs = new SortedDictionary<string, string>(StringComparer.Ordinal);
        var texts = new Dictionary<string, SourceText>(StringComparer.Ordinal);
        MetadataReference reference;
        try
        {
            foreach (string path in FixedInputs.Keys.Concat(sourcePaths))
            {
                var bytes = await File.ReadAllBytesAsync(Path.Combine(root, path));
                string hash = Convert.ToHexStringLower(SHA256.HashData(bytes));
                inputs.Add(path, hash);
                if (FixedInputs.TryGetValue(path, out var expected) && hash != expected)
                    return Unsupported("incomplete_project");
                if (bytes.AsSpan().StartsWith(Encoding.UTF8.Preamble))
                    return Unsupported("incomplete_project");

                var content = Utf8.GetString(bytes);
                if (!FixedInputs.ContainsKey(path))
                    texts.Add(path, SourceText.From(content, Utf8));
            }

            var referencePath = Path.Combine(AppContext.BaseDirectory, "refs", "System.Runtime.dll");
            byte[] referenceBytes = await File.ReadAllBytesAsync(referencePath);
            if (Convert.ToHexString(SHA256.HashData(referenceBytes)) != FixtureReferenceHash)
                return Unsupported("incomplete_project");
            reference = MetadataReference.CreateFromImage(referenceBytes);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or DecoderFallbackException)
        {
            return Unsupported("incomplete_project");
        }

        using var workspace = new AdhocWorkspace();
        var libraryId = ProjectId.CreateNewId();
        var consumerId = ProjectId.CreateNewId();
        var before = workspace.CurrentSolution
            .AddProject(ProjectInfoFor(libraryId, Library, reference))
            .AddProject(ProjectInfoFor(consumerId, Consumer, reference))
            .AddProjectReference(consumerId, new ProjectReference(libraryId));
        foreach (var (projectId, sources) in new[] { (consumerId, ConsumerSources), (libraryId, LibrarySources) })
        {
            foreach (string path in sources)
            {
                var id = DocumentId.CreateNewId(projectId);
                before = before.AddDocument(id, Path.GetFileName(path), texts[path], filePath: path);
            }
        }

        return await ComputeAsync(before, request, inputs, fixture: true);
    }

    // Compare source tokens so formatting is irrelevant but aliases and modifiers stay distinct.
    private static IEnumerable<string> Signature(MethodDeclarationSyntax method)
    {
        static IEnumerable<string> Generics(TypeParameterListSyntax? list)
        {
            if (list is null)
                yield break;
            yield return "<";
            foreach (var parameter in list.Parameters.GetWithSeparators())
                yield return parameter.AsNode() is TypeParameterSyntax type ? type.Identifier.Text : ",";
            yield return ">";
        }

        foreach (var owner in method.Ancestors().OfType<TypeDeclarationSyntax>().Reverse())
        {
            yield return owner.Identifier.Text;
            foreach (var part in Generics(owner.TypeParameterList))
                yield return part;
            yield return ".";
        }
        if (method.ExplicitInterfaceSpecifier is { } qualifier)
            foreach (var token in qualifier.DescendantTokens())
                yield return token.Text;
        yield return method.Identifier.Text;
        foreach (var part in Generics(method.TypeParameterList))
            yield return part;
        yield return "(";
        foreach (var item in method.ParameterList.Parameters.GetWithSeparators())
        {
            if (item.AsNode() is ParameterSyntax parameter)
            {
                foreach (var modifier in parameter.Modifiers)
                    yield return modifier.Text;
                if (parameter.Type is { } type)
                {
                    foreach (var token in type.DescendantTokens().Where(t => !t.IsKind(SyntaxKind.OmittedArraySizeExpressionToken)))
                        yield return token.Text;
                }
                else
                    yield return parameter.Identifier.Text;
            }
            else
                yield return ",";
        }
        yield return ")";
    }

    public static async Task<object> ComputeAsync(Solution before, RenameRequest request,
        IReadOnlyDictionary<string, string> inputs, bool fixture = false)
    {
        var (file, selector, sha256, newName, parameterName, ordered) = request;
        var documents = new List<(string Path, DocumentId Id)>();
        DocumentId? declarationId = null;
        var texts = new Dictionary<string, SourceText>(StringComparer.Ordinal);
        var withBom = new HashSet<string>(StringComparer.Ordinal);
        int ByteOffset(string path, ReadOnlySpan<char> prefix) =>
            Utf8.GetByteCount(prefix) + (withBom.Contains(path) ? Encoding.UTF8.Preamble.Length : 0);

        var multiTarget = before.Projects.GroupBy(p => p.FilePath).Any(g => g.Count() > 1);
        if (multiTarget && (parameterName is not null || ordered is not null))
            return Unsupported("unsupported");
        foreach (var source in before.Projects.SelectMany(p => p.Documents))
        {
            var path = Relative(source.FilePath!);
            // NuGet can include one read-only source in several projects. Check every binding.
            if (texts.ContainsKey(path) && !path.StartsWith("obj/packages/", StringComparison.Ordinal) &&
                (!multiTarget || source.GetLinkedDocumentIds().Length == 0 ||
                 source.GetLinkedDocumentIds().Any(id => before.GetProject(id.ProjectId)?.FilePath != source.Project.FilePath)))
                return path == file ? new { status = "ambiguous", reason = "multiple_bindings" }
                                    : Unsupported("incomplete_project");
            var text = await source.GetTextAsync();
            if (!inputs.TryGetValue(path, out var expected))
                return Unsupported("incomplete_project");
            // Roslyn omits the preamble. Only the exact original digest can establish its presence.
            var bytes = Utf8.GetBytes(text.ToString());
            if (Convert.ToHexStringLower(SHA256.HashData(bytes)) != expected)
            {
                byte[] prefixed = [.. Encoding.UTF8.Preamble, .. bytes];
                if (fixture || Convert.ToHexStringLower(SHA256.HashData(prefixed)) != expected)
                    return Unsupported("incomplete_project");
                withBom.Add(path);
            }
            if (!texts.TryAdd(path, text) && !texts[path].ContentEquals(text))
                return Unsupported("incomplete_project");
            documents.Add((path, source.Id));
            if (path == file)
                declarationId = source.Id;
        }
        if (declarationId is null || !Editable(file))
            return Unsupported("symbol_not_found");
        if (inputs[file] != sha256)
            return new { status = "stale", reason = "input_changed" };
        var document = before.GetDocument(declarationId)!;
        var model = (await document.GetSemanticModelAsync())!;
        var tokens = SyntaxFactory.ParseTokens(selector).ToArray();
        if (tokens.Any(t => t.ContainsDiagnostics || t.LeadingTrivia.Concat(t.TrailingTrivia)
            .Any(v => !v.IsKind(SyntaxKind.WhitespaceTrivia) && !v.IsKind(SyntaxKind.EndOfLineTrivia))))
            return Unsupported("symbol_not_found");

        var selectorTokens = tokens.Where(t => !t.IsKind(SyntaxKind.EndOfFileToken)).Select(t => t.Text).ToArray();
        bool renameClass = selectorTokens is ["type", _];

        SyntaxToken[] Matches(SemanticModel context)
        {
            var nodes = context.SyntaxTree.GetRoot().DescendantNodes();
            if (renameClass)
                return nodes.OfType<ClassDeclarationSyntax>()
                    .Where(c => c.Parent is CompilationUnitSyntax or BaseNamespaceDeclarationSyntax &&
                        c.Identifier.Text == selectorTokens[1])
                    .Select(c => c.Identifier).Take(2).ToArray();
            return nodes.OfType<MethodDeclarationSyntax>()
                .Where(m => Signature(m).SequenceEqual(selectorTokens))
                .Select(m => m.Identifier).Take(2).ToArray();
        }

        var matches = Matches(model);
        if (matches.Length == 0)
            return Unsupported("symbol_not_found");
        if (matches.Length > 1)
            return new { status = "ambiguous", reason = "multiple_bindings" };

        var token = matches[0];
        var target = model.GetDeclaredSymbol(token.Parent!);
        if (target is IMethodSymbol selected && selected.ContainingType.GetMembers(selected.Name).OfType<IMethodSymbol>()
            .Count(member => member.GetDocumentationCommentId() == selected.GetDocumentationCommentId()) > 1)
            return new { status = "ambiguous", reason = "multiple_bindings" };
        if (ordered?.Any(e => e.Type is not null || e.ReturnType is not null) != true && !await CompilesAsync(before))
            return Unsupported("incomplete_project");
        if (target is not (IMethodSymbol { MethodKind: MethodKind.Ordinary } or INamedTypeSymbol { TypeKind: TypeKind.Class }) ||
            target.DeclaringSyntaxReferences.Length != 1)
            return Unsupported("unsupported");

        if (multiTarget)
        {
            foreach (var project in before.Projects.Where(p => p.FilePath == document.Project.FilePath && p.Id != document.Project.Id))
            {
                var linked = project.Documents.SingleOrDefault(d => d.FilePath == document.FilePath);
                if (linked is null)
                    return Unsupported("rename_conflict");
                var other = (await linked.GetSemanticModelAsync())!;
                var declarations = Matches(other);
                if (declarations.Length != 1 || declarations[0].Span != token.Span ||
                    other.GetDeclaredSymbol(declarations[0].Parent!) is not { } peer ||
                    peer.DeclaringSyntaxReferences.Length != 1 || peer.Kind != target.Kind ||
                    peer.GetDocumentationCommentId() != target.GetDocumentationCommentId() ||
                    peer.IsStatic != target.IsStatic ||
                    target is IMethodSymbol method && (peer is not IMethodSymbol m || m.RefKind != method.RefKind ||
                        m.ReturnType.ToDisplayString() != method.ReturnType.ToDisplayString()))
                    return Unsupported("rename_conflict");
            }
        }

        var diagnostics = new List<Site>();
        ISymbol targetSymbol = target;
        if (parameterName is not null || ordered is not null)
        {
            if (target is not IMethodSymbol symbol || token.Parent is not MethodDeclarationSyntax declaration)
                return Unsupported("unsupported");
            // This slice verifies one declaration. Related contracts need a coordinated edit.
            if (symbol.IsOverride || symbol.IsVirtual || symbol.IsAbstract ||
                symbol.ContainingType.TypeKind == TypeKind.Interface ||
                symbol.PartialDefinitionPart is not null || symbol.PartialImplementationPart is not null ||
                symbol.ContainingType.AllInterfaces.SelectMany(i => i.GetMembers(symbol.Name))
                    .Any(m => SymbolEqualityComparer.Default.Equals(
                        symbol.ContainingType.FindImplementationForInterfaceMember(m), symbol)))
                return Unsupported("unsupported");
            if (ordered is not null)
            {
                var list = declaration.ParameterList;
                var result = await ChangeSignatureAsync(document, declaration, symbol, ordered, diagnostics);
                if (result.Edits is null)
                    return diagnostics.Count == 0 ? Unsupported(result.Reason) :
                        new { status = "unsupported", reason = result.Reason, diagnostics };
                SyntaxNode evidence = ordered.All(e => e.ReturnType is not null) ? declaration.ReturnType : list;
                return Candidate(result.Edits, evidence.SpanStart, evidence.ToString());
            }
            var parameter = symbol.Parameters.FirstOrDefault(p => p.Name == parameterName);
            if (parameter is null)
                return Unsupported("symbol_not_found");
            token = declaration.ParameterList.Parameters[parameter.Ordinal].Identifier;
            if (token.Text != parameterName)
                return Unsupported("unsupported");
            if (symbol.Parameters.Any(p => p.Name == newName && p.Ordinal != parameter.Ordinal))
                return Unsupported("rename_conflict");
            targetSymbol = parameter;
        }
        int position = token.SpanStart;
        var name = SyntaxFactory.ParseToken(newName);
        if (!name.IsKind(SyntaxKind.IdentifierToken) || name.ContainsDiagnostics ||
            name.Text != newName || name.ValueText != newName || newName == targetSymbol.Name)
            return Unsupported("invalid_name");

        var oldSpans = await FindSpansAsync(before, targetSymbol, document.Id, token.Span);
        if (oldSpans is null)
            return Unsupported("rename_conflict");

        Solution after;
        try
        {
            after = await Renamer.RenameSymbolAsync(before, targetSymbol, new SymbolRenameOptions(RenameFile: false), newName);
        }
        catch (ArgumentException)
        {
            return Unsupported("rename_conflict");
        }
        if (renameClass && after.GetChanges(before).GetProjectChanges()
            .Any(p => p.GetAddedDocuments().Any() || p.GetRemovedDocuments().Any()))
            return Unsupported("rename_conflict");
        if (!await CompilesAsync(after))
            return Unsupported("rename_conflict");

        var updatedDocument = after.GetDocument(document.Id);
        if (updatedDocument is null)
            return Unsupported("rename_conflict");
        int declarationPosition = position + oldSpans[document.Id]
            .Where(span => span.Start < position).Sum(span => newName.Length - span.Length);
        var updatedModel = (await updatedDocument.GetSemanticModelAsync())!;
        var updatedToken = updatedModel.SyntaxTree.GetRoot().FindToken(declarationPosition);
        ISymbol? updatedSymbol = (targetSymbol, updatedToken.Parent) switch
        {
            (INamedTypeSymbol, ClassDeclarationSyntax c) when updatedToken == c.Identifier =>
                updatedModel.GetDeclaredSymbol(c),
            (IMethodSymbol, MethodDeclarationSyntax m) when updatedToken == m.Identifier =>
                updatedModel.GetDeclaredSymbol(m),
            (IParameterSymbol p, ParameterSyntax arg) when updatedToken == arg.Identifier &&
                updatedModel.GetDeclaredSymbol(arg) is IParameterSymbol renamed && renamed.Ordinal == p.Ordinal =>
                renamed,
            _ => null
        };
        if (updatedSymbol is null || updatedToken.ValueText != newName)
            return Unsupported("rename_conflict");
        var newSpans = await FindSpansAsync(after, updatedSymbol, document.Id, updatedToken.Span);
        if (newSpans is null)
            return Unsupported("rename_conflict");

        var agreed = new Dictionary<string, TextSpan[]>(StringComparer.Ordinal);
        var replacements = new Dictionary<DocumentId, List<TextChange>>();
        foreach (var (path, id) in documents.OrderBy(entry => entry.Path, StringComparer.Ordinal))
        {
            var oldDocument = before.GetDocument(id)!;
            var newDocument = after.GetDocument(id);
            if (newDocument is null || newDocument.FilePath != oldDocument.FilePath)
                return Unsupported("rename_conflict");
            var newRoot = (await newDocument.GetSyntaxRootAsync())!;
            if (newRoot.GetAnnotatedNodesAndTokens(ConflictAnnotation.Kind).Any())
                return Unsupported("rename_conflict");

            // Validate that Roslyn replaced only the requested declaration and that each reference still binds to it.
            int shift = 0;
            var oldLocations = oldSpans[id].Distinct().OrderBy(span => span.Start).ToArray();
            var newLocations = newSpans[id].Distinct().OrderBy(span => span.Start);
            var expectedLocations = new List<TextSpan>();
            foreach (var span in oldLocations)
            {
                expectedLocations.Add(new TextSpan(span.Start + shift, newName.Length));
                shift += newName.Length - span.Length;
            }
            var changes = oldLocations.Select(span => new TextChange(span, newName)).ToList();
            if (!newLocations.SequenceEqual(expectedLocations) ||
                !texts[path].WithChanges(changes).ContentEquals(await newDocument.GetTextAsync()))
                return Unsupported("rename_conflict");

            if (!agreed.TryAdd(path, oldLocations))
            {
                if (!agreed[path].SequenceEqual(oldLocations))
                    return Unsupported("rename_conflict");
                continue;
            }
            if (oldLocations.Length != 0)
                // A diff can combine a constructor and its XML cref into a single replacement.
                replacements[id] = renameClass ? changes : (await newDocument.GetTextChangesAsync(oldDocument)).ToList();
        }
        return Candidate(replacements, position, token.Text);

        object Candidate(Dictionary<DocumentId, List<TextChange>> replacements, int startPosition, string identifier)
        {
            var files = new List<object>();
            foreach (var (path, id) in documents.OrderBy(entry => entry.Path, StringComparer.Ordinal))
            {
                if (!replacements.TryGetValue(id, out var changes))
                    continue;
                var edits = new List<object>();
                string original = texts[path].ToString();
                int previousStart = -1;
                int previousEnd = 0;
                foreach (var change in changes.OrderBy(change => change.Span.Start))
                {
                    var span = change.Span;
                    string oldText = original[span.Start..span.End];
                    string newText = change.NewText!;
                    if (span.Start <= previousStart || span.Start < previousEnd || oldText == newText ||
                        !IsCharacterBoundary(original, span.Start) || !IsCharacterBoundary(original, span.End))
                        return Unsupported("rename_conflict");

                    var start = ByteOffset(path, original.AsSpan(0, span.Start));
                    var end = start + Utf8.GetByteCount(oldText);
                    edits.Add(new { start, end, old = oldText, @new = newText });
                    previousStart = span.Start;
                    previousEnd = span.End;
                }

                if (edits.Count > 0 && !Editable(path))
                    return Unsupported("rename_conflict");
                if (edits.Count > 0)
                    files.Add(new { path, edits });
            }
            if (files.Count == 0)
                return Unsupported("rename_conflict");

            var target = new
            {
                project = Relative(document.Project.FilePath!),
                file,
                offset = ByteOffset(file, texts[file].ToString().AsSpan(0, startPosition)),
                identifier,
                signature = selector,
            };
            if (!fixture)
                return diagnostics.Count == 0 ? new { status = "ok", target, files } :
                    new { status = "ok", target, files, diagnostics };
            var scope = before.Projects.OrderBy(project => project.FilePath, StringComparer.Ordinal).Select(project => new
            {
                project = project.FilePath,
                sources = project.Documents.Select(source => source.FilePath).Order(StringComparer.Ordinal).ToArray(),
            }).ToArray();
            return diagnostics.Count == 0 ? new { status = "ok", target, scope, inputs, files } :
                new { status = "ok", target, scope, inputs, files, diagnostics };
        }

        static string Relative(string path) => Path.GetRelativePath(Environment.CurrentDirectory, path);
        static bool Editable(string path) => !path.Split('/').Contains("obj");
    }

    private static async Task<ILookup<DocumentId, TextSpan>?> FindSpansAsync(
        Solution solution, ISymbol symbol, DocumentId declaration, TextSpan identifier,
        HashSet<(DocumentId, int)>? omissions = null)
    {
        var locations = new List<(DocumentId Document, TextSpan Span)> { (declaration, identifier) };
        foreach (var id in solution.GetDocument(declaration)!.GetLinkedDocumentIds())
            locations.Add((id, identifier));
        // FindReferences reports calls to constructors but omits their declaration tokens.
        if (symbol is INamedTypeSymbol)
        {
            foreach (var id in locations.Select(site => site.Document).ToArray())
            {
                var root = (await solution.GetDocument(id)!.GetSyntaxRootAsync())!;
                if (root.FindToken(identifier.Start).Parent is not ClassDeclarationSyntax type ||
                    type.Identifier.Span != identifier)
                    return null;
                foreach (var member in type.Members)
                {
                    if (member is ConstructorDeclarationSyntax ctor)
                        locations.Add((id, ctor.Identifier.Span));
                    else if (member is DestructorDeclarationSyntax destructor)
                        locations.Add((id, destructor.Identifier.Span));
                }
            }
        }
        var references = await SymbolFinder.FindReferencesAsync(symbol, solution);
        foreach (var reference in references.SelectMany(group => group.Locations))
        {
            if (!solution.ContainsDocument(reference.Document.Id) ||
                reference.IsCandidateLocation && omissions?.Contains((reference.Document.Id, reference.Location.SourceSpan.Start)) != true)
                return null;
            var root = (await reference.Document.GetSyntaxRootAsync())!;
            var token = root.FindToken(reference.Location.SourceSpan.Start, findInsideTrivia: true);
            // These constructor references do not spell the class name.
            if (symbol is INamedTypeSymbol &&
                (token.Parent is ConstructorInitializerSyntax initializer && token == initializer.ThisOrBaseKeyword ||
                 token.Parent is ImplicitObjectCreationExpressionSyntax creation && token == creation.NewKeyword))
                continue;
            if (reference.IsImplicit || !token.IsKind(SyntaxKind.IdentifierToken) || token.ValueText != symbol.Name)
                return null;
            locations.Add((reference.Document.Id, token.Span));
        }
        if (omissions is not null)
            foreach (var (id, position) in omissions)
                locations.Add((id, new TextSpan(position, identifier.Length)));
        return locations.Distinct().ToLookup(location => location.Document, location => location.Span);
    }

    private static ProjectInfo ProjectInfoFor(ProjectId id, string path, MetadataReference reference)
    {
        string name = Path.GetFileNameWithoutExtension(path);
        return ProjectInfo.Create(id, VersionStamp.Create(), name, name, LanguageNames.CSharp, filePath: path,
            compilationOptions: new CSharpCompilationOptions(OutputKind.DynamicallyLinkedLibrary),
            parseOptions: new CSharpParseOptions(LanguageVersion.CSharp14, preprocessorSymbols:
            [
                "TRACE", "DEBUG", "NET", "NETCOREAPP", "NET10_0",
                "NET5_0_OR_GREATER", "NET6_0_OR_GREATER", "NET7_0_OR_GREATER", "NET8_0_OR_GREATER",
                "NET9_0_OR_GREATER", "NET10_0_OR_GREATER", "NETCOREAPP1_0_OR_GREATER", "NETCOREAPP1_1_OR_GREATER",
                "NETCOREAPP2_0_OR_GREATER", "NETCOREAPP2_1_OR_GREATER", "NETCOREAPP2_2_OR_GREATER",
                "NETCOREAPP3_0_OR_GREATER", "NETCOREAPP3_1_OR_GREATER",
            ]),
            metadataReferences: [reference]);
    }

    private static async Task<bool> CompilesAsync(Solution solution)
    {
        foreach (var project in solution.Projects)
        {
            var compilation = await project.GetCompilationAsync();
            if (compilation is null || compilation.GetDiagnostics().Any(diagnostic => diagnostic.Severity == DiagnosticSeverity.Error))
                return false;
        }
        return true;
    }

    private static bool IsCharacterBoundary(string text, int position) =>
        position == text.Length || !char.IsLowSurrogate(text[position]);

    private static object Unsupported(string reason) => new { status = "unsupported", reason };
}
