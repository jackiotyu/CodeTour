import { formatName } from "./util";

export interface User {
  id: string;
  roles: string[];
}

export type SessionID = string;

export function createSession(user: User): SessionID {
  return formatName(user.id);
}

export class SessionStore {
  get(id: string): User | undefined {
    return undefined;
  }
}
