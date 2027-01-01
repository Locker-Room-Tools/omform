using System.Security.Cryptography;
using Microsoft.Build.Construction;
using Microsoft.Build.Evaluation;
using Microsoft.CodeAnalysis;
using Microsoft.CodeAnalysis.CSharp;
using Microsoft.CodeAnalysis.MSBuild;

internal static class SolutionLoader
{
    public static async Task<object> LoadAsync(string entry, string sdk, RenameRequest? rename)
    {
        var root = Environment.CurrentDirectory;
        var dotnet = Directory.GetParent(sdk)!.Parent!.FullName;
        var inputs = new SortedDictionary<string, string>(StringComparer.Ordinal);
        string Input(string? path)
        {
            var name = Path.GetRelativePath(root, path ?? throw new InvalidDataException());
            if (name.StartsWith("../", StringComparison.Ordinal) || !File.Exists(path))
                throw new InvalidDataException($"Missing or external file: {path}");
            if (inputs.ContainsKey(name))
                return name;
            using var stream = File.OpenRead(name);
            inputs[name] = Convert.ToHexStringLower(SHA256.HashData(stream));
            return name;
        }

        void Dependency(string? path)
        {
            if (path == null || !File.Exists(path))
                throw new InvalidDataException($"Unresolved dependency: {path}");
            var full = Path.GetFullPath(path);
            if (!full.StartsWith(sdk + "/", StringComparison.Ordinal) &&
                !full.StartsWith(Path.Combine(dotnet, "sdk-manifests") + "/", StringComparison.Ordinal) &&
                !full.StartsWith(Path.Combine(dotnet, "packs") + "/", StringComparison.Ordinal))
                Input(full);
        }

        if (File.Exists("global.json"))
            Input("global.json");
        var path = Path.GetFullPath(Input(entry));
        var declared = SolutionFile.Parse(path).ProjectsInOrder
            .Where(p => p.ProjectType != SolutionProjectType.SolutionFolder)
            .Select(p => Input(p.AbsolutePath)).ToHashSet(StringComparer.Ordinal);
        var properties = new Dictionary<string, string>
        {
            ["Configuration"] = "Debug",
            ["DesignTimeBuild"] = "true",
            ["BuildingInsideVisualStudio"] = "true",
            ["SolutionDir"] = Path.GetDirectoryName(path) + "/"
        };
        if (Environment.GetEnvironmentVariable("OMFORM_PRIVATE_BUILD") == "1")
        {
            properties["DesignTimeBuild"] = "false";
            properties["DisableRarCache"] = "true";
            properties["DisablePackageAssetsCache"] = "true";
            // Private copies omit Git metadata. MinVer reports its default version as a workspace failure.
            properties["MSBuildWarningsAsMessages"] = "MINVER1001";
        }
        // MSBuildWorkspace can omit unresolved references without a diagnostic.
        using var collection = new ProjectCollection(properties);
        var builds = new Dictionary<(string File, string Output), Microsoft.Build.Evaluation.Project>();
        try
        {
            foreach (var file in declared)
            {
                var outer = collection.LoadProject(Path.GetFullPath(file));
                foreach (var import in outer.Imports)
                    Dependency(import.ImportedProject.FullPath);
                var frameworks = outer.GetPropertyValue("TargetFrameworks")
                    .Split(';', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries);
                if (frameworks.Length == 0)
                    frameworks = [outer.GetPropertyValue("TargetFramework")];
                foreach (var framework in frameworks)
                {
                    var build = outer.GetPropertyValue("TargetFramework") == framework ? outer :
                        collection.LoadProject(outer.FullPath, new Dictionary<string, string>(properties)
                            { ["TargetFramework"] = framework }, null);
                    if (framework.Length == 0 || !builds.TryAdd((file, build.GetPropertyValue("TargetPath")), build))
                        return new { status = "incomplete_project", blocker = "multiple_project_contexts" };
                }
            }
        }
        catch (Microsoft.Build.Exceptions.InvalidProjectFileException ex) when (ex.ErrorCode is "MSB4278" or "MSB4019")
        {
            return new { status = "incomplete_project", blocker = ex.ErrorCode == "MSB4278" ? "visual_studio_import" : "missing_msbuild_import" };
        }
        foreach (var build in builds.Values)
        {
            foreach (var import in build.Imports)
                Dependency(import.ImportedProject.FullPath);
            foreach (var item in build.GetItems("ProjectReference"))
                if (!declared.Contains(Input(item.GetMetadataValue("FullPath"))))
                    throw new InvalidDataException("Project outside the selected solution");
            if (build.GetItems("PackageReference").Count != 0)
            {
                var assetsPath = build.GetPropertyValue("ProjectAssetsFile");
                if (!File.Exists(assetsPath))
                    return new { status = "incomplete_project", blocker = "missing_restore_assets" };
                var assets = Input(assetsPath);
                using var json = System.Text.Json.JsonDocument.Parse(File.ReadAllBytes(assets));
                var restore = json.RootElement.GetProperty("project").GetProperty("restore");
                if (restore.GetProperty("projectPath").GetString() != build.FullPath ||
                    restore.GetProperty("packagesPath").GetString()?.TrimEnd('/') != Path.Combine(root, "obj", "packages"))
                    return new { status = "incomplete_project", blocker = "stale_restore_assets" };
            }
        }

        using var workspace = MSBuildWorkspace.Create(properties);
        workspace.SkipUnrecognizedProjects = false;
        var solution = await workspace.OpenSolutionAsync(path);
        var projects = new List<object>();
        foreach (var project in solution.Projects)
        {
            var file = Input(project.FilePath);
            if (project.ParseOptions is not CSharpParseOptions options || project.OutputFilePath is null ||
                !builds.Remove((file, project.OutputFilePath), out var build))
                return new { status = "incomplete_project", blocker = "multiple_project_contexts" };
            var references = project.ProjectReferences.Select(r => Input(solution.GetProject(r.ProjectId)?.FilePath))
                .Order(StringComparer.Ordinal).ToArray();
            foreach (var item in build.GetItems("ProjectReference"))
                if (!references.Contains(Input(item.GetMetadataValue("FullPath"))))
                    throw new InvalidDataException("Unresolved project reference");
            foreach (var reference in project.MetadataReferences.OfType<PortableExecutableReference>())
                Dependency(reference.FilePath);
            foreach (var analyzer in project.AnalyzerReferences)
                Dependency(analyzer.FullPath);
            var documents = project.Documents.Select(d => Input(d.FilePath)).ToHashSet(StringComparer.Ordinal);
            var sources = documents.Where(name => !name.Split('/').Contains("obj")).Order(StringComparer.Ordinal);
            foreach (var item in build.GetItems("Compile"))
                if (!documents.Contains(Input(item.GetMetadataValue("FullPath"))))
                    throw new InvalidDataException("Missing source document");
            foreach (var doc in project.AdditionalDocuments.Concat<TextDocument>(project.AnalyzerConfigDocuments))
                Dependency(doc.FilePath);
            var compilation = await project.GetCompilationAsync() ?? throw new InvalidDataException();
            var assemblies = compilation.ReferencedAssemblyNames.Select(a => a.Name)
                .ToHashSet(StringComparer.OrdinalIgnoreCase);
            foreach (var item in build.GetItems("Reference"))
            {
                var name = item.EvaluatedInclude.Split(',')[0];
                if (name.EndsWith(".dll", StringComparison.OrdinalIgnoreCase))
                    name = Path.GetFileNameWithoutExtension(name);
                if (!assemblies.Contains(name))
                    throw new InvalidDataException("Unresolved assembly reference");
            }
            // Source errors need operation-specific checks against the bound snapshot.
            if (rename is null && compilation.GetDiagnostics().Any(d => d.Severity == DiagnosticSeverity.Error && !d.Location.IsInSource))
                throw new InvalidDataException("Compilation failed");
            projects.Add(new
            {
                project = file, references, sources,
                framework = build.GetPropertyValue("TargetFramework"),
                symbols = options.PreprocessorSymbolNames.Order(StringComparer.Ordinal)
            });
        }
        if (builds.Count != 0 || projects.Count == 0 || workspace.Diagnostics.Count != 0)
            throw new InvalidDataException(string.Join("\n", workspace.Diagnostics));
        var report = new { status = "ok", solution = entry, configuration = properties["Configuration"],
                           sdk = Path.GetFileName(sdk), projects, inputs };
        if (rename is null)
            return report;

        var candidate = await Rename.ComputeAsync(solution, rename, inputs);
        return new { report.status, report.solution, report.configuration, report.sdk, projects, inputs, candidate };
    }
}
