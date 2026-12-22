export interface SavedFilter {
  id: number;
  name: string;
  query: string;
  createdAt: number;
  updatedAt: number;
}

export interface CreateSavedFilterInput {
  name: string;
  query: string;
}

export interface RenameSavedFilterInput {
  name: string;
}
