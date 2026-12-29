namespace Deribad;

/// <summary>
/// The daemon does not perform a request of an API client. The message has no final period. The API returns it with
/// the HTTP status.
/// </summary>
internal sealed class RequestRefusedException(int status, string message) : Exception(message)
{
    public int Status { get; } = status;
}
