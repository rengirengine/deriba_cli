using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization.Metadata;

namespace Deribad.Api;

/// <summary>The status, the body and the content type of a response.</summary>
internal sealed record ApiResponse(int Status, byte[] Body, string ContentType)
{
    /// <summary>This function runs after the response has been sent.</summary>
    public Action? AfterResponse { get; init; }

    public static ApiResponse FromDocument<T>(int status, T document, JsonTypeInfo<T> type)
    {
        return new ApiResponse(status, JsonSerializer.SerializeToUtf8Bytes(document, type), "application/json");
    }

    public static ApiResponse FromError(int status, string message)
    {
        return FromDocument(status, new ErrorDocument(message), Json.Types.ErrorDocument);
    }

    /// <summary>Returns a response in the text format of Prometheus.</summary>
    public static ApiResponse FromMetrics(string metrics)
    {
        return new ApiResponse(
            StatusCodes.Status200OK, Encoding.UTF8.GetBytes(metrics), "text/plain; version=0.0.4; charset=utf-8");
    }
}

/// <summary>An endpoint of the API. The handler receives the request body.</summary>
internal sealed record ApiEndpoint(string Method, string Path, Func<byte[], Task<ApiResponse>> Handle)
{
    public override string ToString()
    {
        return $"{Method} {Path}";
    }
}
