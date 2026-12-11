package github

import "strings"

// threadQuery asks for one issue or pull request with its discussion. The
// answer's node is what the spool stores, so adding a field here means
// fetching a thread again to have the field.
const threadQuery = `
query($owner: String!, $repo: String!, $number: Int!) {
  rateLimit { remaining resetAt }
  repository(owner: $owner, name: $repo) {
    issueOrPullRequest(number: $number) {
      __typename
      ... on Issue {
        id number title body bodyHTML createdAt updatedAt state
        author { login }
        labels(first: 30) { nodes { name color } }
        comments(first: 100) { ...commentPage }
        timelineItems(first: 100, itemTypes: [CLOSED_EVENT, REOPENED_EVENT]) {
          pageInfo { hasNextPage }
          nodes {
            __typename
            ... on ClosedEvent { actor { login } createdAt stateReason }
            ... on ReopenedEvent { actor { login } createdAt }
          }
        }
      }
      ... on PullRequest {
        id number title body bodyHTML createdAt updatedAt state isDraft
        author { login }
        labels(first: 30) { nodes { name color } }
        baseRefName baseRefOid additions deletions changedFiles
        commits(first: 100) {
          pageInfo { hasNextPage }
          nodes {
            commit {
              oid messageHeadline authoredDate
              author { name email user { login } }
            }
          }
        }
        comments(first: 100) { ...commentPage }
        reviews(first: 100) {
          pageInfo { hasNextPage }
          nodes {
            databaseId state body bodyHTML submittedAt
            author { login }
            comments(first: 100) {
              pageInfo { hasNextPage }
              nodes {
                databaseId body bodyHTML createdAt path diffHunk
                author { login }
                replyTo { databaseId }
              }
            }
          }
        }
        timelineItems(first: 100, itemTypes: [MERGED_EVENT, CLOSED_EVENT, REOPENED_EVENT]) {
          pageInfo { hasNextPage }
          nodes {
            __typename
            ... on MergedEvent { actor { login } createdAt mergeRefName commit { oid } }
            ... on ClosedEvent { actor { login } createdAt stateReason }
            ... on ReopenedEvent { actor { login } createdAt }
          }
        }
      }
    }
  }
}
` + commentPageFragment

// renderedField is the field of a body that holds its HTML as GitHub
// renders it, as the field stands in the queries.
const renderedField = " bodyHTML"

// threadQueryPlain and commentsQueryPlain are threadQuery and
// commentsQuery without the rendered HTML of any body. GitHub fails to
// render some comments and then answers the whole request with 502, so a
// thread GitHub cannot render is fetched as Markdown alone.
var (
	threadQueryPlain   = strings.ReplaceAll(threadQuery, renderedField, "")
	commentsQueryPlain = strings.ReplaceAll(commentsQuery, renderedField, "")
)

// commentsQuery asks for the next page of a thread's comments. A long
// discussion is the one connection that often runs past a page.
const commentsQuery = `
query($id: ID!, $cursor: String!) {
  rateLimit { remaining resetAt }
  node(id: $id) {
    ... on Issue { comments(first: 100, after: $cursor) { ...commentPage } }
    ... on PullRequest { comments(first: 100, after: $cursor) { ...commentPage } }
  }
}
` + commentPageFragment

// commentPageFragment is the shape of one page of comments, shared by
// threadQuery and commentsQuery so the pages can be joined.
const commentPageFragment = `
fragment commentPage on IssueCommentConnection {
  pageInfo { hasNextPage endCursor }
  nodes { databaseId body bodyHTML createdAt author { login } }
}
`

// updatedQuery lists issues or pull requests, the most recently updated
// first. The connection's name is put in place of connectionPlaceholder.
const updatedQuery = `
query($owner: String!, $repo: String!, $cursor: String) {
  rateLimit { remaining resetAt }
  repository(owner: $owner, name: $repo) {
    threads: ` + connectionPlaceholder + `(first: 100, after: $cursor, orderBy: {field: UPDATED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes { number updatedAt }
    }
  }
}
`

const (
	// connectionPlaceholder marks where updatedQuery names its connection.
	connectionPlaceholder = "CONNECTION"

	// The two connections of a repository that hold threads.
	issuesConnection       = "issues"
	pullRequestsConnection = "pullRequests"
)
