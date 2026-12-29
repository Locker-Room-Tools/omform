using Microsoft.CodeAnalysis;
using Microsoft.CodeAnalysis.CSharp;
using Microsoft.CodeAnalysis.CSharp.Syntax;

internal static partial class Rename
{
    private static bool IsResultConversion(DocumentId id, Diagnostic error,
        (DocumentId Id, int Identifier) target, Dictionary<(DocumentId, int), int> calls)
    {
        var expression = error.Location.SourceTree!.GetRoot().FindNode(error.Location.SourceSpan, getInnermostNodeForTie: true);
        if (expression is InvocationExpressionSyntax call)
        {
            var name = call.Expression switch
            {
                MemberAccessExpressionSyntax m => m.Name,
                MemberBindingExpressionSyntax b => b.Name,
                SimpleNameSyntax n => n,
                _ => null
            };
            if (name is not null && calls.ContainsKey((id, name.SpanStart)))
                return true;
        }
        if (id != target.Id || expression.Parent is not (ReturnStatementSyntax or ArrowExpressionClauseSyntax))
            return false;
        var owner = expression.Ancestors().FirstOrDefault(n => n is MethodDeclarationSyntax or
            LocalFunctionStatementSyntax or AnonymousFunctionExpressionSyntax);
        return owner is MethodDeclarationSyntax method && method.Identifier.SpanStart == target.Identifier;
    }

    // A changed result can select another overload through a local inferred with var.
    private static async Task<bool> PreservesCallsAsync(Solution before, Solution after,
        Func<DocumentId, int, int> shift, IMethodSymbol target)
    {
        foreach (var doc in before.Projects.SelectMany(p => p.Documents))
        {
            var old = (await doc.GetSemanticModelAsync())!;
            var current = (await after.GetDocument(doc.Id)!.GetSemanticModelAsync())!;
            var root = await current.SyntaxTree.GetRootAsync();
            foreach (var node in (await old.SyntaxTree.GetRootAsync()).DescendantNodes())
            {
                // Anchor at punctuation that survives edits to the receiver and operands.
                var anchor = node switch
                {
                    BaseArgumentListSyntax list when list.Parent is InvocationExpressionSyntax or
                        BaseObjectCreationExpressionSyntax or ElementAccessExpressionSyntax or ElementBindingExpressionSyntax
                        => list.GetFirstToken(),
                    BinaryExpressionSyntax binary => binary.OperatorToken,
                    AssignmentExpressionSyntax assignment => assignment.OperatorToken,
                    PrefixUnaryExpressionSyntax prefix => prefix.OperatorToken,
                    PostfixUnaryExpressionSyntax postfix => postfix.OperatorToken,
                    _ => default
                };
                if (anchor == default)
                    continue;
                var expression = node is BaseArgumentListSyntax ? node.Parent! : node;
                var prior = old.GetSymbolInfo(expression).Symbol;
                if (prior is null || prior is IMethodSymbol { MethodKind: MethodKind.BuiltinOperator } ||
                    prior.OriginalDefinition.GetDocumentationCommentId() == target.GetDocumentationCommentId())
                    continue;
                int at = shift(doc.Id, anchor.SpanStart);
                if (at >= root.FullSpan.End || root.FindToken(at).Parent is not { } updated ||
                    updated.RawKind != node.RawKind ||
                    current.GetSymbolInfo(updated is BaseArgumentListSyntax ? updated.Parent! : updated).Symbol is not { } next ||
                    prior.OriginalDefinition.GetDocumentationCommentId() != next.OriginalDefinition.GetDocumentationCommentId() ||
                    prior.ToDisplayString() != next.ToDisplayString())
                    return false;
            }
        }
        return true;
    }
}
