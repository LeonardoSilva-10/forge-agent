// hello.ts — smallest possible Forge agent.
//
// Run with: forge run examples/hello.ts
// The value of the last top-level expression is the agent's result.

interface Greeting {
  message: string;
  length: number;
}

function greet(name: string, excited: boolean): Greeting {
  const suffix = excited ? "!!!" : ".";
  const message = `Hello, ${name}${suffix}`;
  return { message, length: message.length };
}

const result: Greeting = greet("Forge", true);

// Last expression → returned to the host and printed as [result:...].
result;
