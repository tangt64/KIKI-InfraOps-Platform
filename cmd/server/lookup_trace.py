"""Observe successful lookup calls in the local Ansible controller."""
import contextvars
import functools
import json
import os
import re

if os.environ.get("KIKI_LOOKUP_TRACE") == "1":
    from ansible.executor.task_executor import TaskExecutor
    from ansible.plugins.loader import action_loader, lookup_loader
    from ansible.utils.display import Display

    current_task = contextvars.ContextVar("kiki_task", default=None)
    execute = TaskExecutor._execute
    def report(kind, name):
        context = current_task.get()
        if context and isinstance(name, str) and re.fullmatch(r"[A-Za-z_][\w.]*", name):
            record = json.dumps({**context, "kind": kind, "name": name}, ensure_ascii=True)
            Display().display("KIKI_ANSIBLE_PLUGIN " + record)

    @functools.wraps(execute)
    def traced_execute(self, *args, **kwargs):
        context = None
        if not self._task.no_log:
            context = {"task": self._task.get_name(), "host": self._host.get_name(), "path": self._task.get_path()}
        token = current_task.set(context)
        try:
            return execute(self, *args, **kwargs)
        finally:
            current_task.reset(token)

    def trace_loader(loader, kind):
        load = loader.get

        @functools.wraps(load)
        def traced_load(name, *args, **kwargs):
            plugin = load(name, *args, **kwargs)
            if isinstance(plugin, type):
                return plugin
            return wrap_plugin(plugin, name, kind)

        loader.get = traced_load

    def wrap_plugin(plugin, name, kind):
        if plugin is None or not isinstance(name, str) or not re.fullmatch(r"[A-Za-z_][\w.]*", name):
            return plugin
        run = getattr(plugin, "run", None)
        if not callable(run) or getattr(run, "_kiki_traced", False):
            return plugin

        @functools.wraps(run)
        def traced_run(*run_args, **run_kwargs):
            result = run(*run_args, **run_kwargs)
            report(kind, name)
            return result

        traced_run._kiki_traced = True
        plugin.run = traced_run
        return plugin

    TaskExecutor._execute = traced_execute
    trace_loader(lookup_loader, "lookup")
    trace_loader(action_loader, "action")

    try:
        from ansible._internal._templating._jinja_plugins import JinjaPluginIntercept
    except ImportError:
        JinjaPluginIntercept = None

    if JinjaPluginIntercept is not None:
        get_filter = JinjaPluginIntercept.__getitem__

        @functools.wraps(get_filter)
        def traced_filter(self, name):
            call = get_filter(self, name)
            if self._plugin_loader.type != "filter" or not current_task.get():
                return call

            @functools.wraps(call)
            def invoke(*args, **kwargs):
                result = call(*args, **kwargs)
                report("filter", name)
                return result

            return invoke

        JinjaPluginIntercept.__getitem__ = traced_filter
