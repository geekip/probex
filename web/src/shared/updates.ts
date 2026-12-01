export type UpdateScope =
  | { topic: 'nodes' | 'files' | 'settings'; node_id?: never }
  | { topic: 'commands' | 'forwards'; node_id: string };

export type FileChange =
  | { kind: 'upsert' | 'content' | 'remove'; path: string }
  | { kind: 'rename'; path: string; destination: string }
  | { kind: 'permissions'; path: string; recursive?: boolean }
  | { kind: 'invalidate' };

type Notices = {
  settings: { type: 'subscribed' | 'change'; node_id?: never };
  nodes: { type: 'subscribed' | 'change'; node_id?: never; id?: string };
  commands: {
    type: 'subscribed' | 'change' | 'output';
    node_id: string;
    id?: string;
  };
  forwards: { type: 'subscribed' | 'change'; node_id: string; id?: string };
  files: {
    type: 'subscribed' | 'change';
    node_id?: string;
    changes?: FileChange[];
    self?: boolean;
  };
};

export type UpdateNotice<Topic extends keyof Notices = keyof Notices> = {
  [T in Topic]: { topic: T } & Notices[T];
}[Topic];

export function updateKey(scope: Pick<UpdateNotice, 'topic' | 'node_id'>) {
  return JSON.stringify([
    scope.topic,
    scope.topic === 'files' ? undefined : scope.node_id,
  ]);
}
