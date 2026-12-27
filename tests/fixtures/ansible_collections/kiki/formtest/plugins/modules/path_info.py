"""Read-only integration fixture for the repeated option editor."""
import os
import stat

from ansible.module_utils.basic import AnsibleModule

DOCUMENTATION = r'''
module: path_info
short_description: Check local path names and types in order
description: Read file metadata without following symlinks or opening files.
author: KIKI
options:
  paths:
    description: Ordered checks.
    type: list
    elements: dict
    required: true
    suboptions:
      name:
        description: Expected basename.
        type: str
        required: true
      path:
        description: Absolute path to inspect.
        type: path
        required: true
      kind:
        description: Expected file type.
        type: str
        choices: [directory, file, link]
        required: true
'''


def main():
    module = AnsibleModule(argument_spec=dict(paths=dict(
        type='list', elements='dict', required=True, options=dict(
            name=dict(type='str', required=True),
            path=dict(type='path', required=True),
            kind=dict(type='str', required=True, choices=['directory', 'file', 'link'])
        ))), supports_check_mode=True)
    checks = {'directory': stat.S_ISDIR, 'file': stat.S_ISREG, 'link': stat.S_ISLNK}
    results = []
    for row in module.params['paths']:
        path = row['path']
        if path not in ('/etc', '/var/log', '/etc/hosts', '/usr/bin'):
            module.fail_json(msg='Outside test fixture scope')
        try:
            mode = os.lstat(path).st_mode
        except OSError as exc:
            module.fail_json(msg=str(exc))
        if os.path.basename(path) != row['name'] or not checks[row['kind']](mode):
            module.fail_json(msg='Unexpected path name or type', row=row)
        results.append(row)
    module.exit_json(changed=False, results=results)


if __name__ == '__main__':
    main()
