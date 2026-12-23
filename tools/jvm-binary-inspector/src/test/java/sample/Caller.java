package sample;

import kotlin.coroutines.Continuation;

public final class Caller {
    public String call(Api api) { return api.echo("ok"); }
    public String callTop(String value) { return Functions.top(value); }
    public Object callSuspend(Api api, Continuation<? super String> continuation) {
        return api.load("ok", continuation);
    }
}
